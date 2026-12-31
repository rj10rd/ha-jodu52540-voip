package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"jodu51642-openwrt/internal/config"
	"jodu51642-openwrt/internal/epdg"
	"jodu51642-openwrt/internal/hal"
	"jodu51642-openwrt/internal/hal/usim"
	"jodu51642-openwrt/internal/ims"
	"jodu51642-openwrt/internal/logging"
	"jodu51642-openwrt/internal/sipserver"
	"jodu51642-openwrt/internal/sms"
	"jodu51642-openwrt/internal/store"
)

type simAuth struct {
	mu sync.Mutex
	m  *modem
	id identity
}

func (a *simAuth) IMSI() string { return a.id.imsi }
func (a *simAuth) AuthenticateAKA(ctx context.Context, rand, autn []byte) (*hal.AKAResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	aid, err := hex.DecodeString(a.id.aid)
	if err != nil || len(aid) < 7 || len(aid) > 16 {
		return nil, errors.New("invalid USIM application")
	}
	// Restore USIM selection without repeating the directory walk on each challenge.
	sel := append([]byte{0, 0xa4, 4, 12, byte(len(aid))}, aid...)
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
		_, s1, s2, err := usim.TransmitISO(ctx, a.m, sel)
		if err != nil || s1 != 0x90 || s2 != 0 {
			if attempt == 0 {
				continue
			}
			return nil, errors.New("USIM selection failed")
		}
		fmt.Println("USIM selected for authentication")
		res, aerr := usim.Authenticate3GPPAKA(ctx, a.m, rand, autn)
		if aerr == nil {
			return res, nil
		}
		var sw *hal.SWError
		if attempt == 0 && errors.As(aerr, &sw) && sw.SW1 == 0x6F {
			continue
		}
		return nil, aerr
	}
	return nil, errors.New("USIM authentication failed")
}

func serveTrial(ctx context.Context, cfg *config.Manager, hub *logging.Hub, db *store.Store, server *sipserver.Server, m *modem, id identity, apiAddr string) error {
	snap := cfg.Snapshot()
	line := snap.Lines[0]
	engine := sms.NewEngine(db, hub.WithModule("sms"), func(lineID string, rec store.MessageRecord) {
		if rec.Direction == "in" && rec.Status == "received" && !server.ForwardText(lineID, "phone", rec.Peer, rec.Body) {
			fmt.Println("Incoming text saved locally, no SIP delivery")
		}
	})
	coord := ims.NewCoordinator(cfg, hub, engine, server, nil)
	ctx, cancel := context.WithCancel(ctx)

	var stMu sync.RWMutex
	tunnelState := "INIT"
	tunnelReason := ""
	imsRegistered := false
	imsError := ""

	var apiSrv *http.Server
	if apiAddr != "" {
		mux := http.NewServeMux()
		mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
			stMu.RLock()
			tState, tReason, reg, iErr := tunnelState, tunnelReason, imsRegistered, imsError
			stMu.RUnlock()
			curLine, ok := cfg.GetLine(line.ID)
			if !ok {
				curLine = line
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":             true,
				"line_id":        curLine.ID,
				"msisdn":         curLine.MSISDN,
				"imsi":           id.imsi,
				"imei":           id.imei,
				"smsc":           curLine.SMSC,
				"tunnel_state":   tState,
				"tunnel_reason":  tReason,
				"ims_registered": reg,
				"ims_error":      iErr,
				"devices":        server.RegisteredDevices(),
			})
		})
		mux.HandleFunc("/messages", func(w http.ResponseWriter, r *http.Request) {
			limit := 100
			if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 500 {
				limit = v
			}
			msgs, err := db.ListRecentMessages(r.Context(), limit)
			w.Header().Set("Content-Type", "application/json")
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			if msgs == nil {
				msgs = []store.MessageRecord{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "messages": msgs})
		})
		mux.HandleFunc("/calls", func(w http.ResponseWriter, r *http.Request) {
			limit := 50
			if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 200 {
				limit = v
			}
			calls, err := db.ListCalls(r.Context(), "", limit)
			w.Header().Set("Content-Type", "application/json")
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			if calls == nil {
				calls = []store.CallRecord{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "calls": calls})
		})
		mux.HandleFunc("/sms", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "POST required"})
				return
			}
			var req struct {
				To   string `json:"to"`
				Body string `json:"body"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			req.To = strings.TrimSpace(req.To)
			if req.To == "" || req.Body == "" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "to and body are required"})
				return
			}
			sendCtx, sendCancel := context.WithTimeout(ctx, 20*time.Second)
			defer sendCancel()
			rec, err := coord.SendSMS(sendCtx, line.ID, req.To, req.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadGateway)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "message": rec})
		})
		if ln, err := net.Listen("tcp", apiAddr); err == nil {
			apiSrv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
			go func() { _ = apiSrv.Serve(ln) }()
		}
	}
	defer func() {
		if apiSrv != nil {
			shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer shutCancel()
			_ = apiSrv.Shutdown(shutCtx)
		}
	}()

	m.allowAuth = true
	auth := &simAuth{m: m, id: id}
	var tunnel *epdg.Tunnel
	var start sync.Once
	var workers sync.WaitGroup
	tunnel = epdg.NewTunnel(epdg.TunnelOptions{Line: line, Global: snap.EPDG, Auth: auth, Logger: hub.WithModule("epdg"),
		OnState: func(state epdg.StatusSnapshot) {
			stMu.Lock()
			tunnelState = string(state.State)
			tunnelReason = state.ReasonCode
			if state.State != epdg.StateConnected {
				imsRegistered = false
			}
			stMu.Unlock()
			fmt.Println("Carrier tunnel", state.State, state.ReasonCode)
			if state.State != epdg.StateConnected {
				return
			}
			start.Do(func() {
				workers.Add(1)
				go func() {
					defer workers.Done()
					coord.OnTunnelUp(ctx, line, auth, tunnel, func(registered bool, errText string, _ string) {
						stMu.Lock()
						imsRegistered = registered
						imsError = errText
						stMu.Unlock()
						fmt.Println("IMS registered", registered)
					})
					cancel()
				}()
			})
		},
	})
	err := tunnel.EstablishAndServe(ctx)
	cancel()
	workers.Wait()
	coord.OnTunnelDown(line.ID)
	tunnel.Close()
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return errors.New("carrier trial ended before normal shutdown")
	}
	return nil
}
