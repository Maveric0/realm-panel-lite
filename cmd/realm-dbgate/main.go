// realm-dbgate runs on the database server. It accepts only TLS 1.3
// connections that present a client certificate signed by our private CA and
// passes them to the local MySQL. Without the certificate nobody reaches
// MySQL at all, so MySQL and its accounts stay off the internet.
package main

import (
	"crypto/tls"
	"crypto/x509"
	"flag"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

func main() {
	listen := flag.String("listen", ":23306", "public listen address")
	backend := flag.String("backend", "127.0.0.1:3306", "MySQL address")
	certFile := flag.String("cert", "/etc/realm-dbgate/server.pem", "server certificate")
	keyFile := flag.String("key", "/etc/realm-dbgate/server.key", "server key")
	caFile := flag.String("client-ca", "/etc/realm-dbgate/ca.pem", "CA that signs client certificates")
	maxConns := flag.Int64("max-conns", 200, "maximum concurrent connections")
	flag.Parse()
	log.SetFlags(0)

	cert, err := tls.LoadX509KeyPair(*certFile, *keyFile)
	if err != nil {
		log.Fatal(err)
	}
	caPEM, err := os.ReadFile(*caFile)
	if err != nil {
		log.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		log.Fatal("client CA: no certificate")
	}
	tc := &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS13,
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("realm-dbgate: %s -> %s", *listen, *backend)
	var active atomic.Int64
	var failMu sync.Mutex
	var fails int
	go func() { // summarize rejected handshakes instead of logging each scanner
		for range time.Tick(10 * time.Minute) {
			failMu.Lock()
			if fails > 0 {
				log.Printf("rejected %d connections without a valid client certificate", fails)
				fails = 0
			}
			failMu.Unlock()
		}
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Printf("accept: %v", err)
			time.Sleep(time.Second)
			continue
		}
		if active.Load() >= *maxConns {
			c.Close()
			continue
		}
		active.Add(1)
		go func(c net.Conn) {
			defer active.Add(-1)
			defer c.Close()
			tcpc := c.(*net.TCPConn)
			tcpc.SetKeepAlive(true)
			tcpc.SetKeepAlivePeriod(30 * time.Second)
			c.SetDeadline(time.Now().Add(10 * time.Second))
			t := tls.Server(c, tc)
			if err := t.Handshake(); err != nil {
				failMu.Lock()
				fails++
				failMu.Unlock()
				return
			}
			c.SetDeadline(time.Time{})
			b, err := net.DialTimeout("tcp", *backend, 5*time.Second)
			if err != nil {
				log.Printf("backend: %v", err)
				return
			}
			defer b.Close()
			done := make(chan struct{}, 2)
			go func() { io.Copy(b, t); b.(*net.TCPConn).CloseWrite(); done <- struct{}{} }()
			go func() { io.Copy(t, b); t.CloseWrite(); done <- struct{}{} }()
			<-done
			<-done
		}(c)
	}
}
