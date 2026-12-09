package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// Rule tests: a user picks some of their own rules (administrators too: only
// their own) and every server that runs each rule tcpings each of the rule's
// targets 4 times, from where the traffic really leaves.
//
// The panel cannot call the servers, so a test is a job the servers fetch:
// each agent long-polls GET /api/agent/tests, runs what it got and posts the
// results back. The page polls the job until every server answered or gave
// up. Jobs live in memory for a while; nothing is stored.

const (
	ruleTestMaxRules = 50               // rules in one test
	ruleTestPings    = 4                // connections per target
	ruleTestPickup   = 20 * time.Second // a server that has not fetched its part by then is not coming
	ruleTestRun      = 40 * time.Second // nor one that fetched it but did not answer
	ruleTestKeep     = 10 * time.Minute
)

// targetPing: one target as one server saw it. MS: each connection's time
// in milliseconds; -1 when it timed out or failed, -2 when it was refused
// (the host answered, nothing listens on the port).
type targetPing struct {
	Target string    `json:"target"`
	Addr   string    `json:"addr,omitempty"` // the address it resolved to
	MS     []float64 `json:"ms,omitempty"`
	Err    string    `json:"err,omitempty"`
}

// ruleTestPart: one rule on one server.
type ruleTestPart struct {
	RuleID  int64        `json:"rule_id"`
	Server  string       `json:"server"` // the server's name
	State   string       `json:"state"`  // waiting, running, done, failed
	Err     string       `json:"err,omitempty"`
	Targets []targetPing `json:"targets,omitempty"`

	serverID string
	queued   time.Time
	taken    time.Time
}

type ruleTestJob struct {
	ID      string
	UserID  int64
	Created time.Time
	Rules   []int64
	Parts   []*ruleTestPart
}

// agentTestTask: what a server is asked to do.
type agentTestTask struct {
	Job    string `json:"job"`
	RuleID int64  `json:"rule_id"`
}

// agentTestResult: what it answers.
type agentTestResult struct {
	Job     string       `json:"job"`
	RuleID  int64        `json:"rule_id"`
	Err     string       `json:"err,omitempty"`
	Targets []targetPing `json:"targets"`
}

type ruleTests struct {
	mu    sync.Mutex
	jobs  map[string]*ruleTestJob
	queue map[string][]agentTestTask // server id → tasks not fetched yet
	wake  map[string]chan struct{}   // closed when the server has new tasks
}

func newRuleTests() *ruleTests {
	return &ruleTests{jobs: map[string]*ruleTestJob{}, queue: map[string][]agentTestTask{}, wake: map[string]chan struct{}{}}
}

func (t *ruleTests) wakeCh(server string) chan struct{} {
	c := t.wake[server]
	if c == nil {
		c = make(chan struct{})
		t.wake[server] = c
	}
	return c
}

// expire: forget old jobs, and give up on parts no server took or answered.
func (t *ruleTests) expire(now time.Time) {
	for id, j := range t.jobs {
		if now.Sub(j.Created) > ruleTestKeep {
			delete(t.jobs, id)
			continue
		}
		for _, p := range j.Parts {
			switch {
			case p.State == "waiting" && now.Sub(p.queued) > ruleTestPickup:
				p.State, p.Err = "failed", "这台服务器没有响应测试"
			case p.State == "running" && now.Sub(p.taken) > ruleTestRun:
				p.State, p.Err = "failed", "测试超时，没有收到结果"
			}
		}
	}
	for srv, q := range t.queue {
		keep := q[:0]
		for _, k := range q {
			if j := t.jobs[k.Job]; j != nil && now.Sub(j.Created) <= ruleTestPickup {
				keep = append(keep, k)
			}
		}
		if len(keep) == 0 {
			delete(t.queue, srv)
		} else {
			t.queue[srv] = keep
		}
	}
}

// ruleServers: the online servers that run rule id now, by their rule sets.
func (a *App) ruleServers(id int64) []agentReport {
	var out []agentReport
	online := a.hub.online()
	places := make([]string, len(online))
	for i, rep := range online {
		places[i] = a.hub.placeOf(rep.ServerID, rep.Region)
	}
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	for i, rep := range online {
		rs := a.hub.sets[places[i]]
		if rs == nil {
			continue
		}
		for _, r := range rs.set.Rules {
			if r.ID == id {
				out = append(out, rep)
				break
			}
		}
	}
	return out
}

// handleRuleTest: POST /api/rules/test {ids}: start a test of the user's
// own rules.
func (a *App) handleRuleTest(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if len(req.IDs) == 0 {
		writeErr(w, userErr(400, "请先选择要测试的规则"))
		return
	}
	if len(req.IDs) > ruleTestMaxRules {
		writeErr(w, userErr(400, "一次最多测试 "+strconv.Itoa(ruleTestMaxRules)+" 条规则"))
		return
	}
	if !a.limits.allow("ruletest:"+strconv.FormatInt(u.ID, 10), 12, time.Minute) {
		writeErr(w, userErr(429, "测试太频繁，请稍后再试"))
		return
	}
	s := a.store.Get()
	seen := map[int64]bool{}
	var ids []int64
	for _, id := range req.IDs {
		x := s.Rules[id]
		if x == nil || x.UserID != u.ID { // only one's own rules, administrators included
			writeErr(w, userErr(404, "规则不存在"))
			return
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	now := time.Now()
	job := &ruleTestJob{ID: randomHex(12), UserID: u.ID, Created: now, Rules: ids}
	t := a.tests
	t.mu.Lock()
	t.expire(now)
	woken := map[string]bool{}
	for _, id := range ids {
		srvs := a.ruleServers(id)
		if len(srvs) == 0 {
			job.Parts = append(job.Parts, &ruleTestPart{RuleID: id, State: "failed", Err: "这条规则现在没有在任何服务器上运行（已暂停、套餐到期或端口冲突）"})
			continue
		}
		for _, rep := range srvs {
			job.Parts = append(job.Parts, &ruleTestPart{RuleID: id, Server: rep.Name, State: "waiting", serverID: rep.ServerID, queued: now})
			t.queue[rep.ServerID] = append(t.queue[rep.ServerID], agentTestTask{Job: job.ID, RuleID: id})
			woken[rep.ServerID] = true
		}
	}
	t.jobs[job.ID] = job
	for srv := range woken {
		close(t.wakeCh(srv))
		delete(t.wake, srv)
	}
	view := job.view()
	t.mu.Unlock()
	writeJSON(w, 200, view)
}

type ruleTestView struct {
	ID    string          `json:"id"`
	Done  bool            `json:"done"`
	Rules []int64         `json:"rules"`
	Parts []*ruleTestPart `json:"parts"`
}

func (j *ruleTestJob) view() ruleTestView {
	v := ruleTestView{ID: j.ID, Done: true, Rules: j.Rules}
	for _, p := range j.Parts {
		c := *p
		v.Parts = append(v.Parts, &c)
		if p.State == "waiting" || p.State == "running" {
			v.Done = false
		}
	}
	sort.SliceStable(v.Parts, func(i, k int) bool { return v.Parts[i].Server < v.Parts[k].Server })
	return v
}

// handleRuleTestGet: GET /api/rules/test/{id}: the job so far.
func (a *App) handleRuleTestGet(w http.ResponseWriter, r *http.Request, u *authUser) {
	t := a.tests
	t.mu.Lock()
	t.expire(time.Now())
	j := t.jobs[r.PathValue("id")]
	if j == nil || j.UserID != u.ID {
		t.mu.Unlock()
		writeErr(w, userErr(404, "测试已过期，请重新测试"))
		return
	}
	v := j.view()
	t.mu.Unlock()
	writeJSON(w, 200, v)
}

// handleAgentTests: GET /api/agent/tests answers with this server's tasks at
// once, or waits up to 25 seconds for some (204 if none). A removed agent
// gets 410, also when it was removed while it waited: a normal answer tells
// it that it is allowed again, so none is given (503) before the panel has
// read the removed servers.
func (a *App) handleAgentTests(w http.ResponseWriter, r *http.Request) {
	id, ok := a.agentAuth(w, r)
	if !ok || a.refuseUnsure(w) {
		return
	}
	timeout := time.NewTimer(25 * time.Second)
	defer timeout.Stop()
	t := a.tests
	for {
		if a.refuseRemoved(w, id) {
			return
		}
		t.mu.Lock()
		t.expire(time.Now())
		tasks := t.queue[id]
		if len(tasks) > 0 {
			delete(t.queue, id)
			now := time.Now()
			for _, k := range tasks {
				if j := t.jobs[k.Job]; j != nil {
					for _, p := range j.Parts {
						if p.RuleID == k.RuleID && p.serverID == id && p.State == "waiting" {
							p.State, p.taken = "running", now
						}
					}
				}
			}
			t.mu.Unlock()
			writeJSON(w, 200, tasks)
			return
		}
		wake := t.wakeCh(id)
		t.mu.Unlock()
		select {
		case <-wake:
		case <-timeout.C:
			if !a.refuseRemoved(w, id) && !a.refuseUnsure(w) {
				w.WriteHeader(http.StatusNoContent)
			}
			return
		case <-r.Context().Done():
			return
		}
	}
}

// handleAgentTestResult: POST /api/agent/tests with one or more results.
func (a *App) handleAgentTestResult(w http.ResponseWriter, r *http.Request) {
	id, ok := a.agentAuth(w, r)
	if !ok || a.refuseRemoved(w, id) {
		return
	}
	var res []agentTestResult
	if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
		writeErr(w, userErr(400, "bad results"))
		return
	}
	t := a.tests
	t.mu.Lock()
	for _, x := range res {
		j := t.jobs[x.Job]
		if j == nil {
			continue
		}
		for _, p := range j.Parts {
			if p.RuleID != x.RuleID || p.serverID != id || (p.State != "running" && p.State != "waiting") {
				continue
			}
			p.State, p.Err, p.Targets = "done", trimStr(x.Err, 200), cleanPings(x.Targets)
			if x.Err != "" {
				p.State = "failed"
			}
		}
	}
	t.mu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true})
}

func trimStr(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// cleanPings: what an agent sent, within sane bounds.
func cleanPings(in []targetPing) []targetPing {
	if len(in) > 32 {
		in = in[:32]
	}
	out := make([]targetPing, 0, len(in))
	for _, p := range in {
		q := targetPing{Target: trimStr(p.Target, 300), Addr: trimStr(p.Addr, 64), Err: trimStr(p.Err, 200)}
		for i, ms := range p.MS {
			if i >= ruleTestPings {
				break
			}
			if ms != -2 && (ms < 0 || ms > 60000 || ms != ms) {
				ms = -1
			}
			q.MS = append(q.MS, ms)
		}
		out = append(out, q)
	}
	return out
}

// ---------------- agent side ----------------

// testLoop fetches rule tests from the panel and runs them. While the panel
// has this server removed, the same request is the check whether it is
// allowed again: made after removedCheck, then less and less often; any
// normal answer means it is.
func (a *Agent) testLoop(ctx context.Context) {
	wait := removedCheck
	for ctx.Err() == nil {
		removed := a.isRemoved()
		if removed {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			wait = min(wait*2, removedCheckMax)
		} else {
			wait = removedCheck
		}
		tasks, err := a.fetchTests(ctx)
		if err != nil {
			if a.isRemoved() {
				continue // removed (now or before): the wait above
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		if removed {
			a.allowedAgain()
		}
		if len(tasks) > 0 {
			go a.runTests(ctx, tasks)
		}
	}
}

func (a *Agent) fetchTests(ctx context.Context) ([]agentTestTask, error) {
	rctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	req, err := a.request(rctx, "GET", "/api/agent/tests", nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.poll.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent:
		return nil, nil
	case http.StatusOK:
		var tasks []agentTestTask
		err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tasks)
		return tasks, err
	case http.StatusGone:
		a.removedByPanel(resp.Body)
	}
	return nil, fmt.Errorf("tests from panel: %d", resp.StatusCode)
}

// pingTargets: each target resolved as for forwarding (never to an address
// a rule may not use), then ruleTestPings TCP connections, a second apart.
func (a *Agent) pingTargets(ctx context.Context, ts []Target) []targetPing {
	out := make([]targetPing, len(ts))
	var wg sync.WaitGroup
	for i, tg := range ts {
		out[i].Target = tg.String()
		wg.Add(1)
		go func(p *targetPing, tg Target) {
			defer wg.Done()
			addr, why := a.resolveTarget(ctx, tg)
			if why != "" {
				p.Err = why
				return
			}
			p.Addr = addr
			for n := 0; n < ruleTestPings; n++ {
				if n > 0 {
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Second):
					}
				}
				p.MS = append(p.MS, tcping(ctx, addr, 2*time.Second))
			}
		}(&out[i], tg)
	}
	wg.Wait()
	return out
}

// resolveTarget: "ip:port" for a target, IPv4 first, or why not.
func (a *Agent) resolveTarget(ctx context.Context, tg Target) (string, string) {
	port := strconv.Itoa(tg.Port)
	if ip, err := netip.ParseAddr(tg.Host); err == nil {
		if why := a.forbidden(ip); why != "" {
			return "", why
		}
		return net.JoinHostPort(ip.Unmap().String(), port), ""
	}
	rctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(rctx, "ip", tg.Host)
	if err != nil || len(ips) == 0 {
		return "", "域名解析失败"
	}
	sort.SliceStable(ips, func(i, k int) bool { return ips[i].Unmap().Is4() && !ips[k].Unmap().Is4() })
	for _, ip := range ips {
		if a.forbidden(ip) == "" {
			return net.JoinHostPort(ip.Unmap().String(), port), ""
		}
	}
	return "", "域名解析到了不允许的地址"
}

// tcping: how long a TCP connection to addr takes to open, in milliseconds
// (one decimal); -2 refused, -1 timed out or failed otherwise.
func tcping(ctx context.Context, addr string, timeout time.Duration) float64 {
	d := net.Dialer{Timeout: timeout}
	start := time.Now()
	c, err := d.DialContext(ctx, "tcp", addr)
	if errors.Is(err, syscall.ECONNREFUSED) {
		return -2
	}
	if err != nil {
		return -1
	}
	ms := float64(time.Since(start).Microseconds()) / 1000
	c.Close()
	return float64(int(ms*10+0.5)) / 10
}

// runTests: each rule's targets tcpinged, the rules side by side.
func (a *Agent) runTests(ctx context.Context, tasks []agentTestTask) {
	rules := map[int64]agentRule{}
	for _, r := range a.rules() {
		rules[r.ID] = r
	}
	results := make([]agentTestResult, len(tasks))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, k := range tasks {
		results[i] = agentTestResult{Job: k.Job, RuleID: k.RuleID, Targets: []targetPing{}}
		r, ok := rules[k.RuleID]
		if !ok {
			results[i].Err = "这台服务器还没收到这条规则，请稍后再试"
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, r agentRule) {
			defer func() { <-sem; wg.Done() }()
			results[i].Targets = a.pingTargets(ctx, r.targetList())
		}(i, r)
	}
	wg.Wait()
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := a.request(rctx, "POST", "/api/agent/tests", results)
	if err != nil {
		return
	}
	if resp, err := a.client.Do(req); err == nil {
		resp.Body.Close()
	}
}
