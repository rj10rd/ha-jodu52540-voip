// A single-line gateway for a JODU52140. A carrier session requires an explicit live mode.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"jodu51642-openwrt/internal/config"
	"jodu51642-openwrt/internal/epdg/netstack"
	"jodu51642-openwrt/internal/ims/media"
	"jodu51642-openwrt/internal/logging"
	"jodu51642-openwrt/internal/sipserver"
	"jodu51642-openwrt/internal/store"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func bench() error {
	v, err := netstack.New(netstack.Config{IPv4: netip.MustParseAddr("192.0.2.1"), IPv6: netip.MustParseAddr("2001:db8::1")})
	if err != nil {
		return errors.New("virtual network initialization failed")
	}
	defer v.Close()
	fmt.Println("In-memory IPv4 and IPv6 network initialized")
	for _, aligned := range []bool{false, true} {
		codec := media.NewAMRCodec(aligned)
		defer codec.Close()
		frame := make([]byte, 160)
		for i := range frame {
			frame[i] = byte((i * 29) % 255)
		}
		start := time.Now()
		for range 100 {
			payload, err := codec.PCMUToAMRPayload(frame)
			if err != nil {
				return errors.New("AMR encoding failed")
			}
			out, err := codec.AMRPayloadToPCMU(payload)
			if err != nil || len(out) != 160 {
				return errors.New("AMR decoding failed")
			}
		}
		fmt.Printf("100 PCMU/AMR-NB round trips (aligned=%t) in %d ms\n", aligned, time.Since(start).Milliseconds())
	}
	return nil
}

func run() error {
	var m modem
	flag.StringVar(&m.config, "ssh-config", "", "OpenSSH config for the ODU")
	flag.StringVar(&m.key, "dropbear-key", "", "OpenWrt dbclient key for the ODU")
	flag.StringVar(&m.telnetAddr, "telnet-addr", "", "ODU Telnet host:port (e.g. 192.168.225.1:2323)")
	sipIP := flag.String("sip-ip", "", "SIP listen address")
	sipPort := flag.String("sip-port", "", "SIP listen port")
	oduHost := flag.String("odu-host", "root@192.168.225.1", "ODU SSH destination")
	oduPort := flag.String("odu-port", "22", "ODU SSH port")
	dbFlag := flag.String("db", "", "Database path override")
	apiAddr := flag.String("api-addr", "", "Loopback HTTP API listen address (default 127.0.0.1:18088 in serve mode)")
	verbose := flag.Bool("v", false, "Verbose debug logging to stderr")
	mode := flag.String("mode", "probe", "probe, local-test, lan-test (no SIM) trial (5 minutes), or serve")
	flag.Parse()
	ip, port, user := "127.0.0.1", "25065", "testphone"
	switch *mode {
	case "probe", "local-test":
	case "lan-test":
		ip = "192.168.1.1"
	case "trial":
		ip, port, user = "127.0.0.1", "5060", "phone"
		if m.telnetAddr == "" && ((m.key == "" && m.config == "") || (m.key != "" && m.config != "")) {
			return errors.New("trial mode requires -telnet-addr, -dropbear-key, or -ssh-config")
		}
	case "serve":
		ip, port, user = "192.168.1.1", "5060", "phone"
		if m.telnetAddr == "" && (m.key == "" || m.config != "") {
			return errors.New("live mode requires -telnet-addr or a dedicated ODU key (-dropbear-key)")
		}
	default:
		return errors.New("unknown mode")
	}
	m.host = *oduHost
	m.port = *oduPort
	if m.telnetAddr == "" && (!oduHostRe.MatchString(m.host) || !oduPortRe.MatchString(m.port)) {
		return errors.New("invalid ODU SSH destination")
	}
	if *sipIP != "" { ip = *sipIP }
	if *sipPort != "" { port = *sipPort }
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var password string
	if *mode != "probe" {
		line, err := bufio.NewReader(io.LimitReader(os.Stdin, 130)).ReadString('\n')
		password = strings.TrimSpace(line)
		if err != nil || len(password) < 24 || len(password) > 128 {
			return errors.New("provide a private 24-128 character SIP password via stdin")
		}
	}
	var id identity
	if *mode != "lan-test" {
		probe, cancel := context.WithTimeout(ctx, 90*time.Second)
		var err error
		id, err = m.inspect(probe)
		cancel()
		if err != nil {
			return err
		}
		if *mode == "probe" {
			return nil
		}
	}
	if *mode != "trial" && *mode != "serve" {
		if err := bench(); err != nil {
			return err
		}
	}
	settings, err := config.LoadOrInit("")
	if err != nil {
		return errors.New("initializing in-memory SIP configuration failed")
	}
	line := config.LineConfig{ID: "local-test", Enabled: true, ProxyMode: "direct", SIPAccounts: []config.SIPAccount{{Username: user, Password: password}}}
	if *mode == "trial" || *mode == "serve" {
		line.ID = "jodu"
		line.JioODU = true
		line.IMSI, line.IMEI, line.MCC, line.MNC, line.SMSC = id.imsi, id.imei, id.mcc, id.mnc, id.smsc
	}
	settings.UpdateGlobal(func(c *config.Config) {
		c.SIP.ListenUDP = ip + ":" + port
		c.SIP.ListenTCP = ""
		c.SIP.ListenTLS = ""
		c.SIP.RoutingMode = "account"
		c.Server.AdvertiseAddress = ip
		c.Lines = []config.LineConfig{line}
	})
	dbPath := ":memory:"
	if *mode == "trial" || *mode == "serve" {
		syscall.Umask(0077)
		dbPath = "/etc/jodu/gateway.db"
		if *dbFlag != "" {
			dbPath = *dbFlag
		}
	}
	db, err := store.Open(dbPath)
	if err != nil {
		return errors.New("cannot open message database")
	}
	defer db.Close()
	logOut := io.Discard
	logLvl := "error"
	if *verbose {
		logOut = os.Stderr
		logLvl = "debug"
	}
	hub := logging.NewHub(logLvl, 64, logOut)
	slog.SetDefault(hub.WithModule("gateway"))
	server := sipserver.NewServer(settings, db, hub.WithModule("sip"), nil)
	if err := server.Start(); err != nil || !server.UDPReady() {
		return errors.New("SIP listener unavailable")
	}
	defer server.Close()
	fmt.Println("SIP listener ready", ip+":"+port)
	if *mode == "serve" {
		m.ensureIMSPDP(ctx)
		addr := *apiAddr
		if addr == "" {
			addr = "127.0.0.1:18088"
		}
		return serveTrial(ctx, settings, hub, db, server, &m, id, addr)
	}
	if *mode == "trial" {
		trial, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		return serveTrial(trial, settings, hub, db, server, &m, id, *apiAddr)
	}
	select {
	case <-ctx.Done():
	case <-time.After(12 * time.Second):
	}
	return nil
}
