package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"math/big"
	"math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

// USDT payments on TRON (TRC-20), BNB Smart Chain (BEP-20) and Polygon
// PoS. TRON nodes answer the same JSON-RPC as the EVM chains; only its
// addresses (base58, T…) and explorer links differ.
//
// Every order paid in USDT gets an exact amount: its CNY price at the live
// USDT/CNY rate, rounded up to a cent of USDT, plus a suffix of
// 0.0001–0.0099 that no other open order on the same chain has. The panel
// reads the USDT contract's Transfer logs to the administrator's wallet
// (only blocks the chain calls final and at least usdtChain.Conf deep) and
// credits the order whose amount arrived. A transfer that does not match
// exactly (an exchange took its fee, a late payment) can be claimed with
// its transaction hash if it is at least the order's amount.
//
// The rate is the median of the cheapest offers to sell USDT for CNY on
// the OKX, Binance and HTX P2P markets; without them CoinGecko, then the
// USD/CNY exchange rate; without any for two hours, the administrator's
// fallback rate.

const (
	usdtTTL       = 30 * time.Minute // an order's amount is reserved this long
	usdtHold      = 10 * time.Minute // and kept from other orders this much longer
	usdtLate      = 24 * time.Hour   // a payment may arrive this long after the order
	usdtSkew      = 2 * time.Minute  // block time vs database clock
	usdtScanEvery = 15 * time.Second
	usdtChunk     = 2000 // blocks per eth_getLogs
	usdtChunks    = 10   // eth_getLogs calls per chain per round
	usdtStartBack = time.Hour
	usdtMaxBack   = 48 * time.Hour
	usdtCent      = 10000 // micro-USDT in 0.01 USDT

	usdtRateEvery  = 10 * time.Minute
	usdtRateRetry  = time.Minute
	usdtRateMaxAge = 2 * time.Hour
	usdtRateMin    = 4.0 // CNY per USDT; anything outside is a broken source
	usdtRateMax    = 10.0
)

type usdtChain struct {
	Key       string // orders.usdt_chain
	PayType   string // orders.pay_type
	Name      string // shown to the user
	Token     string // the USDT contract, lower case
	Decimals  int
	Conf      uint64 // blocks below the head, on top of the chain's finality
	BlockSecs float64
	RPCs      []string
	TxURL     string
	Tron      bool // base58 addresses (T…), hashes without 0x in links
}

var usdtChains = []*usdtChain{
	{Key: "trx", PayType: "usdt_trx", Name: "TRON (TRC20)", Token: "0xa614f803b6fd780986a42c78ec9c7f77e6ded13c", // TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t
		Decimals: 6, Conf: 2, BlockSecs: 3, RPCs: []string{"https://tron-rpc.publicnode.com/jsonrpc", "https://api.trongrid.io/jsonrpc"}, TxURL: "https://tronscan.org/#/transaction/", Tron: true},
	{Key: "bsc", PayType: "usdt_bsc", Name: "BNB Smart Chain (BEP20)", Token: "0x55d398326f99059ff775485246999027b3197955",
		Decimals: 18, Conf: 15, BlockSecs: 0.45, RPCs: []string{"https://bsc-rpc.publicnode.com", "https://bsc.drpc.org"}, TxURL: "https://bscscan.com/tx/"},
	{Key: "pol", PayType: "usdt_pol", Name: "Polygon PoS", Token: "0xc2132d05d31c914a87c6611c10748aeb04b58e8f",
		Decimals: 6, Conf: 32, BlockSecs: 2, RPCs: []string{"https://polygon-bor-rpc.publicnode.com", "https://polygon.drpc.org"}, TxURL: "https://polygonscan.com/tx/"},
}

const transferTopic = "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"

var (
	evmAddrRe = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)
	txHashRe  = regexp.MustCompile(`^0x[0-9a-fA-F]{64}$`)
)

const b58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

// tronHex: a TRON address (base58 T…, checksum checked) as the 0x form its
// JSON-RPC uses, lower case; ok is false for anything else.
func tronHex(addr string) (string, bool) {
	if len(addr) != 34 || addr[0] != 'T' {
		return "", false
	}
	n := new(big.Int)
	for i := 0; i < len(addr); i++ {
		d := strings.IndexByte(b58Alphabet, addr[i])
		if d < 0 {
			return "", false
		}
		n.Mul(n, big.NewInt(58)).Add(n, big.NewInt(int64(d)))
	}
	if n.BitLen() > 25*8 {
		return "", false
	}
	b := n.FillBytes(make([]byte, 25))
	sum := sha256.Sum256(b[:21])
	sum = sha256.Sum256(sum[:])
	if b[0] != 0x41 || !bytes.Equal(sum[:4], b[21:]) {
		return "", false
	}
	return "0x" + hex.EncodeToString(b[1:21]), true
}

// tronAddr: the 0x form back as a base58 T… address; "" if it is not one.
func tronAddr(h string) string {
	raw, err := hex.DecodeString(strings.TrimPrefix(strings.ToLower(h), "0x"))
	if err != nil || len(raw) != 20 {
		return ""
	}
	b := append([]byte{0x41}, raw...)
	sum := sha256.Sum256(b)
	sum = sha256.Sum256(sum[:])
	b = append(b, sum[:4]...)
	n := new(big.Int).SetBytes(b)
	var out []byte
	for m, r := big.NewInt(58), new(big.Int); n.Sign() > 0; {
		n.DivMod(n, m, r)
		out = append(out, b58Alphabet[r.Int64()])
	}
	slices.Reverse(out)
	return string(out) // a leading 0x41 byte never encodes to a leading '1'
}

// showAddr: an address as the chain's wallets and explorers write it.
func (c *usdtChain) showAddr(h string) string {
	if c.Tron {
		if t := tronAddr(h); t != "" {
			return t
		}
	}
	return h
}

// txLink: the explorer page of a transaction (hash with or without 0x).
func (c *usdtChain) txLink(hash string) string {
	h := strings.TrimPrefix(strings.ToLower(hash), "0x")
	if c.Tron {
		return c.TxURL + h
	}
	return c.TxURL + "0x" + h
}

func usdtChainByPay(t string) *usdtChain {
	for _, c := range usdtChains {
		if c.PayType == t {
			return c
		}
	}
	return nil
}

func usdtChainByKey(k string) *usdtChain {
	for _, c := range usdtChains {
		if c.Key == k {
			return c
		}
	}
	return nil
}

func isUSDTPay(t string) bool { return usdtChainByPay(t) != nil }

// fmtUSDT: micro-USDT as "12.3456" (at least two decimals).
func fmtUSDT(micro int64) string {
	s := fmt.Sprintf("%d.%06d", micro/1e6, micro%1e6)
	s = strings.TrimRight(s, "0")
	if i := strings.IndexByte(s, '.'); len(s)-i < 3 {
		s += strings.Repeat("0", 3-(len(s)-i))
	}
	return s
}

// usdtBase: fen at rate CNY per USDT, in micro-USDT rounded up to a cent.
func usdtBase(fen int, rate float64) int64 {
	return int64(math.Ceil(float64(fen)*1e4/rate/usdtCent-1e-9)) * usdtCent
}

// ---------------- state ----------------

type usdtState struct {
	assign sync.Mutex // amounts are picked one order at a time

	mu      sync.Mutex
	rate    float64 // CNY per USDT, before the markup
	src     string
	at      time.Time
	sources map[string]float64
	rpc     map[string]int    // chain → index of the RPC that worked last
	errs    map[string]string // last error logged per chain
	http    *http.Client
}

func newUSDTState() *usdtState {
	return &usdtState{rpc: map[string]int{}, errs: map[string]string{}, http: &http.Client{Timeout: 15 * time.Second}}
}

// usdtAddr: the administrator's wallet on the chain in the 0x form the
// chain's logs use, lower case, or "".
func (a *App) usdtAddr(c *usdtChain) string {
	s := a.store.Get()
	if s == nil {
		return ""
	}
	v := strings.TrimSpace(s.Settings["usdt_"+c.Key+"_addr"])
	if c.Tron {
		h, _ := tronHex(v)
		return h
	}
	v = strings.ToLower(v)
	if !evmAddrRe.MatchString(v) {
		return ""
	}
	return v
}

func (a *App) usdtMarkup() float64 {
	s := a.store.Get()
	if s == nil {
		return 0
	}
	m, err := strconv.ParseFloat(s.Settings["usdt_markup"], 64)
	if err != nil || m < -10 || m > 30 {
		return 0
	}
	return m
}

// usdtRate: CNY per USDT the customer pays at (markup applied), and where
// it came from; 0 when there is no usable rate.
func (a *App) usdtRate() (float64, string) {
	a.usdt.mu.Lock()
	rate, src, at := a.usdt.rate, a.usdt.src, a.usdt.at
	a.usdt.mu.Unlock()
	if rate == 0 || time.Since(at) > usdtRateMaxAge {
		rate, src = 0, ""
		if s := a.store.Get(); s != nil {
			if f, err := strconv.ParseFloat(s.Settings["usdt_rate_fallback"], 64); err == nil && f >= usdtRateMin && f <= usdtRateMax {
				rate, src = f, "fallback"
			}
		}
	}
	if rate == 0 {
		return 0, ""
	}
	return rate / (1 + a.usdtMarkup()/100), src
}

// usdtTypes: the USDT pay types that can take orders now.
func (a *App) usdtTypes() []string {
	var out []string
	if r, _ := a.usdtRate(); r == 0 {
		return nil
	}
	for _, c := range usdtChains {
		if a.usdtAddr(c) != "" {
			out = append(out, c.PayType)
		}
	}
	return out
}

func (a *App) usdtEnabled() bool {
	for _, c := range usdtChains {
		if a.usdtAddr(c) != "" {
			return true
		}
	}
	return false
}

// usdtRun: the rate and the chain watchers; the database keeps each payment
// once.
func (a *App) usdtRun(ctx context.Context) {
	go a.usdtRateLoop(ctx)
	t := time.NewTicker(usdtScanEvery)
	defer t.Stop()
	for {
		for _, c := range usdtChains {
			addr := a.usdtAddr(c)
			if addr == "" {
				continue
			}
			sctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			err := a.usdtScan(sctx, c, addr)
			cancel()
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			a.usdt.mu.Lock()
			if a.usdt.errs[c.Key] != msg {
				if msg != "" {
					log.Printf("usdt %s: %s", c.Key, msg)
				} else {
					log.Printf("usdt %s: watching again", c.Key)
				}
				a.usdt.errs[c.Key] = msg
			}
			a.usdt.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ---------------- rate ----------------

func (a *App) usdtRateLoop(ctx context.Context) {
	for {
		wait := usdtRateEvery
		if a.usdtEnabled() {
			fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			rate, src, all := fetchUSDTRate(fctx, a.usdt.http)
			cancel()
			if rate > 0 {
				a.usdt.mu.Lock()
				first := a.usdt.rate == 0
				a.usdt.rate, a.usdt.src, a.usdt.at, a.usdt.sources = rate, src, time.Now(), all
				a.usdt.mu.Unlock()
				if first {
					log.Printf("usdt rate %.4f CNY (%s)", rate, src)
				}
			} else {
				log.Printf("usdt rate: no source answered")
				wait = usdtRateRetry
			}
		} else {
			wait = usdtRateRetry
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

type rateSource struct {
	name string
	p2p  bool
	get  func(ctx context.Context, c *http.Client) ([]float64, error)
}

var usdtRateSources = []rateSource{
	{"okx", true, func(ctx context.Context, c *http.Client) ([]float64, error) {
		var r struct {
			Data struct {
				Sell []struct {
					Price string `json:"price"`
				} `json:"sell"`
			} `json:"data"`
		}
		err := getJSON(ctx, c, "GET", "https://www.okx.com/v3/c2c/tradingOrders/books?quoteCurrency=CNY&baseCurrency=USDT&side=sell&paymentMethod=all&userType=all&receivingAds=false", nil, &r)
		var out []float64
		for _, x := range r.Data.Sell {
			out = append(out, parseF(x.Price))
		}
		return out, err
	}},
	{"binance", true, func(ctx context.Context, c *http.Client) ([]float64, error) {
		var r struct {
			Data []struct {
				Adv struct {
					Price string `json:"price"`
				} `json:"adv"`
			} `json:"data"`
		}
		body := map[string]any{"asset": "USDT", "fiat": "CNY", "tradeType": "BUY", "page": 1, "rows": 10, "payTypes": []string{}}
		err := getJSON(ctx, c, "POST", "https://p2p.binance.com/bapi/c2c/v2/friendly/c2c/adv/search", body, &r)
		var out []float64
		for _, x := range r.Data {
			out = append(out, parseF(x.Adv.Price))
		}
		return out, err
	}},
	{"htx", true, func(ctx context.Context, c *http.Client) ([]float64, error) {
		var r struct {
			Data []struct {
				Price string `json:"price"`
			} `json:"data"`
		}
		err := getJSON(ctx, c, "GET", "https://www.htx.com/-/x/otc/v1/data/trade-market?coinId=2&currency=172&tradeType=sell&currPage=1&payMethod=0&acceptOrder=0&blockType=general&online=1&range=0&onlyTradable=false", nil, &r)
		var out []float64
		for _, x := range r.Data {
			out = append(out, parseF(x.Price))
		}
		return out, err
	}},
	{"coingecko", false, func(ctx context.Context, c *http.Client) ([]float64, error) {
		var r struct {
			Tether struct {
				CNY float64 `json:"cny"`
			} `json:"tether"`
		}
		err := getJSON(ctx, c, "GET", "https://api.coingecko.com/api/v3/simple/price?ids=tether&vs_currencies=cny", nil, &r)
		return []float64{r.Tether.CNY}, err
	}},
	{"usd-cny", false, func(ctx context.Context, c *http.Client) ([]float64, error) {
		var r struct {
			Rates map[string]float64 `json:"rates"`
		}
		err := getJSON(ctx, c, "GET", "https://open.er-api.com/v6/latest/USD", nil, &r)
		return []float64{r.Rates["CNY"]}, err
	}},
}

func parseF(s string) float64 {
	f, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return f
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	v = append([]float64(nil), v...)
	sort.Float64s(v)
	if n := len(v); n%2 == 1 {
		return v[n/2]
	} else {
		return (v[n/2-1] + v[n/2]) / 2
	}
}

// fetchUSDTRate asks every source at once. A P2P source counts with the
// median of its five cheapest offers.
func fetchUSDTRate(ctx context.Context, c *http.Client) (float64, string, map[string]float64) {
	got := make([]float64, len(usdtRateSources))
	var wg sync.WaitGroup
	for i, s := range usdtRateSources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			prices, err := s.get(ctx, c)
			if err != nil {
				return
			}
			var ok []float64
			for _, p := range prices {
				if p >= usdtRateMin && p <= usdtRateMax {
					ok = append(ok, p)
				}
			}
			if s.p2p {
				sort.Float64s(ok)
				ok = ok[:min(len(ok), 5)]
			}
			got[i] = median(ok)
		}()
	}
	wg.Wait()
	all := map[string]float64{}
	var p2p []float64
	var names []string
	for i, s := range usdtRateSources {
		if got[i] == 0 {
			continue
		}
		all[s.name] = got[i]
		if s.p2p {
			p2p = append(p2p, got[i])
			names = append(names, s.name)
		}
	}
	if len(p2p) > 0 {
		return math.Round(median(p2p)*10000) / 10000, strings.Join(names, "+"), all
	}
	for i, s := range usdtRateSources {
		if got[i] > 0 {
			return got[i], s.name, all
		}
	}
	return 0, "", all
}

const usdtUA = "realm-panel"

func getJSON(ctx context.Context, c *http.Client, method, url string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", usdtUA)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(b, out)
}

// ---------------- JSON-RPC ----------------

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// rpc calls the chain, starting with the node that answered last and
// moving on to the next when one fails.
func (a *App) rpc(ctx context.Context, c *usdtChain, method string, params []any, out any) error {
	a.usdt.mu.Lock()
	start := a.usdt.rpc[c.Key]
	a.usdt.mu.Unlock()
	var last error
	for i := range c.RPCs {
		n := (start + i) % len(c.RPCs)
		err := rpcCall(ctx, a.usdt.http, c.RPCs[n], method, params, out)
		if err == nil {
			if i > 0 {
				a.usdt.mu.Lock()
				a.usdt.rpc[c.Key] = n
				a.usdt.mu.Unlock()
			}
			return nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	return last
}

func rpcCall(ctx context.Context, hc *http.Client, url, method string, params []any, out any) error {
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *rpcErr         `json:"error"`
	}
	if err := getJSON(ctx, hc, "POST", url, map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params}, &r); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if r.Error != nil {
		return fmt.Errorf("%s: %s", method, cleanMsg(r.Error.Message))
	}
	if len(r.Result) == 0 || string(r.Result) == "null" {
		return fmt.Errorf("%s: no result", method)
	}
	return json.Unmarshal(r.Result, out)
}

type hexU64 uint64

func (h *hexU64) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := strconv.ParseUint(strings.TrimPrefix(s, "0x"), 16, 64)
	*h = hexU64(v)
	return err
}

func hexNum(n uint64) string { return "0x" + strconv.FormatUint(n, 16) }

type evmLog struct {
	Address   string   `json:"address"`
	Topics    []string `json:"topics"`
	Data      string   `json:"data"`
	Block     hexU64   `json:"blockNumber"`
	BlockTime *hexU64  `json:"blockTimestamp"`
	TxHash    string   `json:"transactionHash"`
	Index     hexU64   `json:"logIndex"`
	Removed   bool     `json:"removed"`
}

type evmBlock struct {
	Number hexU64 `json:"number"`
	Time   hexU64 `json:"timestamp"`
}

// safeHead: the newest block the panel trusts: final for the chain and at
// least Conf below the newest one.
func (a *App) safeHead(ctx context.Context, c *usdtChain) (uint64, error) {
	var latest hexU64
	if err := a.rpc(ctx, c, "eth_blockNumber", []any{}, &latest); err != nil {
		return 0, err
	}
	var fin evmBlock
	if err := a.rpc(ctx, c, "eth_getBlockByNumber", []any{"finalized", false}, &fin); err != nil {
		return 0, err
	}
	head := uint64(fin.Number)
	if uint64(latest) < c.Conf {
		return 0, errors.New("chain too short")
	}
	return min(head, uint64(latest)-c.Conf), nil
}

func (a *App) blockTime(ctx context.Context, c *usdtChain, n uint64) (time.Time, error) {
	var b evmBlock
	if err := a.rpc(ctx, c, "eth_getBlockByNumber", []any{hexNum(n), false}, &b); err != nil {
		return time.Time{}, err
	}
	return time.Unix(int64(b.Time), 0).UTC(), nil
}

func padAddr(addr string) string {
	return "0x000000000000000000000000" + strings.TrimPrefix(addr, "0x")
}

// usdtPayment: one transfer of USDT to the wallet.
type usdtPayment struct {
	Chain   string    `json:"chain"`
	TxHash  string    `json:"tx_hash"`
	Index   int       `json:"log_index"`
	Block   uint64    `json:"block"`
	Time    time.Time `json:"time"`
	From    string    `json:"from"`
	Micro   int64     `json:"micro"`
	Amount  string    `json:"amount"`
	OrderID string    `json:"order_id"`
	How     string    `json:"how"` // "auto" or "claim"
	TxURL   string    `json:"tx_url"`
}

// transfer reads a log as a USDT transfer to addr; ok is false for any
// other log.
func (c *usdtChain) transfer(l evmLog, addr string) (p usdtPayment, ok bool) {
	if l.Removed || !strings.EqualFold(l.Address, c.Token) || len(l.Topics) != 3 ||
		!strings.EqualFold(l.Topics[0], transferTopic) || !strings.EqualFold(l.Topics[2], padAddr(addr)) || !txHashRe.MatchString(l.TxHash) {
		return p, false
	}
	data := strings.TrimPrefix(l.Data, "0x")
	if len(data) != 64 || len(l.Topics[1]) != 66 {
		return p, false
	}
	v, okv := new(big.Int).SetString(data, 16)
	if !okv {
		return p, false
	}
	if c.Decimals > 6 {
		v.Quo(v, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(c.Decimals-6)), nil))
	}
	if !v.IsInt64() || v.Int64() <= 0 || v.Int64() > 1e15 {
		return p, false
	}
	p = usdtPayment{Chain: c.Key, TxHash: strings.ToLower(l.TxHash), Index: int(l.Index), Block: uint64(l.Block),
		From: "0x" + strings.ToLower(l.Topics[1][26:]), Micro: v.Int64()}
	if l.BlockTime != nil && *l.BlockTime > 0 {
		p.Time = time.Unix(int64(*l.BlockTime), 0).UTC()
	}
	return p, true
}

// ---------------- watching the chain ----------------

func (a *App) usdtScan(ctx context.Context, c *usdtChain, addr string) error {
	head, err := a.safeHead(ctx, c)
	if err != nil {
		return err
	}
	var from uint64
	var was string
	err = a.db.QueryRowContext(ctx, `SELECT addr, next_block FROM usdt_scan WHERE chain=?`, c.Key).Scan(&was, &from)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if err == sql.ErrNoRows || was != addr {
		// A new wallet: start an hour back.
		from = head - min(head, uint64(usdtStartBack.Seconds()/c.BlockSecs))
		if _, err := a.db.ExecContext(ctx, `INSERT INTO usdt_scan (chain, addr, next_block) VALUES (?,?,?) ON DUPLICATE KEY UPDATE addr=VALUES(addr), next_block=VALUES(next_block)`, c.Key, addr, from); err != nil {
			return err
		}
	}
	if back := uint64(usdtMaxBack.Seconds() / c.BlockSecs); head > back && from < head-back {
		log.Printf("usdt %s: the panel was away long; scanning from %s ago", c.Key, usdtMaxBack)
		from = head - back
	}
	for i := 0; i < usdtChunks && from <= head; i++ {
		to := min(head, from+usdtChunk-1)
		var logs []evmLog
		if err := a.rpc(ctx, c, "eth_getLogs", []any{map[string]any{
			"fromBlock": hexNum(from), "toBlock": hexNum(to), "address": c.Token,
			"topics": []any{transferTopic, nil, padAddr(addr)},
		}}, &logs); err != nil {
			return err
		}
		for _, l := range logs {
			p, ok := c.transfer(l, addr)
			if !ok {
				continue
			}
			if _, err := a.usdtRecord(ctx, c, p); err != nil {
				return err
			}
		}
		// The mark only moves forward, past the blocks just read.
		if _, err := a.db.ExecContext(ctx, `UPDATE usdt_scan SET next_block=? WHERE chain=? AND addr=? AND next_block<?`, to+1, c.Key, addr, to+1); err != nil {
			return err
		}
		from = to + 1
	}
	return nil
}

// usdtRecord saves a payment (once) and gives it to its order if one
// matches. It returns the order the payment belongs to, if any.
func (a *App) usdtRecord(ctx context.Context, c *usdtChain, p usdtPayment) (string, error) {
	if p.Time.IsZero() {
		t, err := a.blockTime(ctx, c, p.Block)
		if err != nil {
			return "", err
		}
		p.Time = t
	}
	res, err := a.db.ExecContext(ctx, `INSERT IGNORE INTO usdt_payments (chain, tx_hash, log_index, block, block_time, from_addr, micro, created_at) VALUES (?,?,?,?,?,?,?,UTC_TIMESTAMP())`,
		p.Chain, p.TxHash, p.Index, p.Block, p.Time, p.From, p.Micro)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var id sql.NullString
		err := a.db.QueryRowContext(ctx, `SELECT order_id FROM usdt_payments WHERE chain=? AND tx_hash=? AND log_index=?`, p.Chain, p.TxHash, p.Index).Scan(&id)
		return id.String, err
	}
	log.Printf("usdt %s: %s USDT from %s in %s", c.Key, fmtUSDT(p.Micro), p.From, p.TxHash)
	id, err := a.usdtMatch(ctx, c, p)
	if err != nil || id == "" {
		return "", err
	}
	if err := a.usdtCredit(ctx, id, p, "auto", 0); err != nil {
		if errors.Is(err, errUSDTTaken) {
			return "", nil
		}
		return "", err
	}
	return id, nil
}

// usdtMatch: the pending order that asked for exactly this amount on this
// chain. While an order's amount is reserved no other open order has it,
// so a payment in that time is clear. A later one goes to an order only if
// no other order created before it asked for the same amount.
func (a *App) usdtMatch(ctx context.Context, c *usdtChain, p usdtPayment) (string, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT id, usdt_expires FROM orders WHERE usdt_chain=? AND usdt_micro=? AND status IN ('pending','cancelled') AND created_at<=? AND created_at>=?`,
		c.Key, p.Micro, p.Time.Add(usdtSkew), p.Time.Add(-usdtLate))
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var inWindow, all []string
	for rows.Next() {
		var id string
		var exp sql.NullTime
		if err := rows.Scan(&id, &exp); err != nil {
			return "", err
		}
		all = append(all, id)
		if exp.Valid && !p.Time.After(exp.Time.Add(usdtHold)) {
			inWindow = append(inWindow, id)
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	switch {
	case len(inWindow) == 1:
		return inWindow[0], nil
	case len(inWindow) == 0 && len(all) == 1:
		return all[0], nil
	case len(all) > 1:
		log.Printf("usdt %s: %s matches %d orders (%v); left for a claim", c.Key, p.TxHash, len(all), all)
	}
	return "", nil
}

var errUSDTTaken = errors.New("payment already used")

// usdtCredit ties the payment to the order and credits it, in one
// transaction: a payment pays one order, an order is paid once. atLeast
// (micro-USDT) is checked against what arrived when set.
func (a *App) usdtCredit(ctx context.Context, id string, p usdtPayment, how string, atLeast int64) error {
	err := a.writeTx(ctx, func(tx *sql.Tx) error {
		var status string
		var fen int
		if err := tx.QueryRowContext(ctx, `SELECT status, amount_fen FROM orders WHERE id=? FOR UPDATE`, id).Scan(&status, &fen); err != nil {
			return err
		}
		if status != "pending" && status != "cancelled" { // a late payment still pays a cancelled order
			return errUSDTTaken
		}
		res, err := tx.ExecContext(ctx, `UPDATE usdt_payments SET order_id=?, how=? WHERE chain=? AND tx_hash=? AND log_index=? AND order_id IS NULL AND micro>=?`,
			id, how, p.Chain, p.TxHash, p.Index, atLeast)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errUSDTTaken
		}
		return a.creditOrderTx(ctx, tx, id, strings.TrimPrefix(p.TxHash, "0x"), fen, true)
	})
	if err == nil {
		log.Printf("usdt %s: order %s paid by %s (%s)", p.Chain, id, p.TxHash, how)
		a.tgPaidNotice(id)
	}
	return err
}

// ---------------- orders ----------------

type usdtInfo struct {
	Chain   string `json:"chain"`
	Network string `json:"network"`
	Token   string `json:"token"`
	Address string `json:"address"`
	Amount  string `json:"amount"`
	Micro   int64  `json:"micro"`
	Rate    string `json:"rate"` // CNY per USDT
}

// usdtCheckout gives the order its USDT amount (keeping the one it has
// while that is reserved) and returns what the payment dialog shows.
func (a *App) usdtCheckout(ctx context.Context, id string, fen int, c *usdtChain, deadline time.Time) (*checkoutResp, error) {
	addr := a.usdtAddr(c)
	if addr == "" {
		return nil, userErr(400, "不支持这种支付方式")
	}
	a.usdt.assign.Lock()
	defer a.usdt.assign.Unlock()
	var chain, rate string
	var micro int64
	var exp sql.NullTime
	var status string
	if err := a.db.QueryRowContext(ctx, `SELECT status, usdt_chain, usdt_micro, usdt_rate, usdt_expires FROM orders WHERE id=?`, id).Scan(&status, &chain, &micro, &rate, &exp); err != nil {
		return nil, errDB
	}
	if status == "paid" {
		return nil, userErr(409, "订单已支付")
	}
	if status != "pending" {
		return nil, errOrderCancelled
	}
	now := time.Now().UTC()
	if chain != c.Key || micro <= 0 || !exp.Valid || exp.Time.Sub(now) < time.Minute {
		r, _ := a.usdtRate()
		if r == 0 {
			return nil, userErr(503, "暂时拿不到 USDT 汇率，请稍后再试或换一种支付方式")
		}
		base := usdtBase(fen, r)
		taken := map[int64]bool{}
		rows, err := a.db.QueryContext(ctx, `SELECT usdt_micro FROM orders WHERE usdt_chain=? AND status IN ('pending','cancelled') AND id<>? AND usdt_expires>?`, c.Key, id, now.Add(-usdtHold))
		if err != nil {
			return nil, errDB
		}
		for rows.Next() {
			var m int64
			if rows.Scan(&m) == nil {
				taken[m] = true
			}
		}
		rows.Close()
		pick := int64(0)
		if chain == c.Key && micro-micro%usdtCent == base && micro%usdtCent != 0 && !taken[micro] {
			pick = micro // same amount as before: a late payment of it still fits
		}
		for off, k := rand.IntN(99), 0; pick == 0 && k < 99; k++ {
			if m := base + int64((off+k)%99+1)*100; !taken[m] {
				pick = m
			}
		}
		if pick == 0 {
			return nil, userErr(503, "同时等待 USDT 付款的订单太多，请几分钟后再试")
		}
		micro, rate = pick, strconv.FormatFloat(r, 'f', 4, 64)
		until := now.Add(usdtTTL)
		if deadline.Before(until) {
			until = deadline // reserved no longer than the order lives
		}
		exp = sql.NullTime{Time: until.Truncate(time.Second), Valid: true}
		if _, err := a.db.ExecContext(ctx, `UPDATE orders SET pay_type=?, usdt_chain=?, usdt_micro=?, usdt_rate=?, usdt_expires=? WHERE id=? AND status='pending'`,
			c.PayType, c.Key, micro, rate, exp.Time, id); err != nil {
			return nil, errDB
		}
	}
	show := c.showAddr(addr)
	png, err := qrcode.Encode(show, qrcode.Medium, 320)
	if err != nil {
		return nil, err
	}
	return &checkoutResp{OrderID: id, AmountFen: fen, PayType: c.PayType,
		QRImage:   "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
		ExpiresIn: int(exp.Time.Sub(now).Seconds()),
		USDT:      &usdtInfo{Chain: c.Key, Network: c.Name, Token: c.showAddr(c.Token), Address: show, Amount: fmtUSDT(micro), Micro: micro, Rate: rate}}, nil
}

// claimHash: a pasted hash or explorer link as 0x plus 64 hex digits.
// TronScan writes hashes without 0x and links them as …/#/transaction/<hash>.
func claimHash(s string) (string, bool) {
	h := strings.ToLower(strings.TrimSpace(s))
	for _, sep := range []string{"/tx/", "/transaction/"} {
		if i := strings.LastIndex(h, sep); i >= 0 { // a pasted explorer link
			h = h[i+len(sep):]
			if j := strings.IndexAny(h, "/?#& "); j >= 0 {
				h = h[:j]
			}
		}
	}
	if !strings.HasPrefix(h, "0x") {
		h = "0x" + h
	}
	return h, txHashRe.MatchString(h)
}

// handleUSDTClaim: POST /api/orders/{id}/usdt-claim {tx_hash}. For a
// transfer the watcher could not give to the order: the amount was not
// exact (at least the order's amount without the suffix), or it came late.
func (a *App) handleUSDTClaim(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		TxHash string `json:"tx_hash"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	hash, ok := claimHash(req.TxHash)
	if !ok {
		writeErr(w, userErr(400, "交易哈希格式不对：64 位十六进制（BSC、Polygon 的以 0x 开头）"))
		return
	}
	o, err := a.loadOrder(r.Context(), r.PathValue("id"), u)
	if err != nil {
		writeErr(w, err)
		return
	}
	if o.Status == "paid" {
		writeJSON(w, 200, o)
		return
	}
	c := usdtChainByKey(o.USDTChain)
	if c == nil || (o.Status != "pending" && o.Status != "cancelled") || o.USDTMicro <= 0 {
		writeErr(w, userErr(400, "这个订单不是 USDT 订单"))
		return
	}
	addr := a.usdtAddr(c)
	if addr == "" {
		writeErr(w, userErr(400, "收款地址已更换，请联系管理员"))
		return
	}
	if !a.limits.allow("usdtclaim:"+strconv.FormatInt(u.ID, 10), 10, 10*time.Minute) {
		writeErr(w, userErr(429, "提交太频繁，请稍后再试"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var rc struct {
		Status hexU64   `json:"status"`
		Block  hexU64   `json:"blockNumber"`
		Logs   []evmLog `json:"logs"`
	}
	if err := a.rpc(ctx, c, "eth_getTransactionReceipt", []any{hash}, &rc); err != nil {
		writeErr(w, userErr(404, "在 "+c.Name+" 上找不到这笔交易：请确认网络选对了，或者稍等一分钟再试"))
		return
	}
	if rc.Status != 1 {
		writeErr(w, userErr(400, "这笔交易在链上执行失败了"))
		return
	}
	head, err := a.safeHead(ctx, c)
	if err != nil {
		writeErr(w, userErr(503, "暂时连不上区块链节点，请稍后再试"))
		return
	}
	if uint64(rc.Block) > head {
		writeErr(w, userErr(409, "交易还在确认中，请一分钟后再试"))
		return
	}
	var pays []usdtPayment
	for _, l := range rc.Logs {
		if p, ok := c.transfer(l, addr); ok {
			pays = append(pays, p)
		}
	}
	if len(pays) == 0 {
		writeErr(w, userErr(400, "这笔交易没有向收款地址转 USDT（"+c.Name+"）"))
		return
	}
	need := o.USDTMicro - o.USDTMicro%usdtCent
	for _, p := range pays {
		owner, err := a.usdtRecord(ctx, c, p)
		if err != nil {
			writeErr(w, errDB)
			return
		}
		if owner == o.ID {
			break
		}
		if owner != "" {
			writeErr(w, userErr(409, "这笔转账已经用于其他订单"))
			return
		}
		if p.Time.IsZero() {
			if p.Time, err = a.blockTime(ctx, c, p.Block); err != nil {
				writeErr(w, userErr(503, "暂时连不上区块链节点，请稍后再试"))
				return
			}
		}
		if p.Time.Before(o.CreatedAt.Add(-usdtSkew)) {
			writeErr(w, userErr(400, "这笔转账早于订单创建时间，不能用于这个订单"))
			return
		}
		if p.Micro < need {
			writeErr(w, userErr(400, fmt.Sprintf("到账 %s USDT，少于订单金额 %s USDT，请联系管理员处理", fmtUSDT(p.Micro), fmtUSDT(o.USDTMicro))))
			return
		}
		if err := a.usdtCredit(ctx, o.ID, p, "claim", need); err != nil {
			if errors.Is(err, errUSDTTaken) {
				writeErr(w, userErr(409, "这笔转账已经用于其他订单"))
				return
			}
			writeErr(w, errDB)
			return
		}
		log.Printf("usdt %s: user %d claimed %s for %s", c.Key, u.ID, hash, o.ID)
		break
	}
	o, err = a.loadOrder(r.Context(), o.ID, u)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, o)
}

// ---------------- admin ----------------

type usdtAdmin struct {
	Rate     float64            `json:"rate"` // before the markup
	Source   string             `json:"source"`
	At       *time.Time         `json:"at"`
	Sources  map[string]float64 `json:"sources"`
	Charged  float64            `json:"charged"` // what customers pay at
	ChargeBy string             `json:"charge_by"`
	Errors   map[string]string  `json:"errors"`
	Payments []usdtPayment      `json:"payments"`
}

func (a *App) usdtAdminView(ctx context.Context) usdtAdmin {
	v := usdtAdmin{Errors: map[string]string{}, Payments: []usdtPayment{}}
	a.usdt.mu.Lock()
	v.Rate, v.Source, v.Sources = a.usdt.rate, a.usdt.src, a.usdt.sources
	if !a.usdt.at.IsZero() {
		t := a.usdt.at
		v.At = &t
	}
	for k, e := range a.usdt.errs {
		if e != "" {
			v.Errors[k] = e
		}
	}
	a.usdt.mu.Unlock()
	v.Charged, v.ChargeBy = a.usdtRate()
	rows, err := a.db.QueryContext(ctx, `SELECT chain, tx_hash, log_index, block, block_time, from_addr, micro, COALESCE(order_id,''), how FROM usdt_payments ORDER BY block_time DESC LIMIT 30`)
	if err != nil {
		return v
	}
	defer rows.Close()
	for rows.Next() {
		var p usdtPayment
		if rows.Scan(&p.Chain, &p.TxHash, &p.Index, &p.Block, &p.Time, &p.From, &p.Micro, &p.OrderID, &p.How) == nil {
			p.Amount = fmtUSDT(p.Micro)
			if c := usdtChainByKey(p.Chain); c != nil {
				p.TxURL = c.txLink(p.TxHash)
				p.From = c.showAddr(p.From)
			}
			v.Payments = append(v.Payments, p)
		}
	}
	return v
}
