package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"jodu51642-openwrt/internal/hal"
	"jodu51642-openwrt/internal/hal/usim"
)

// The modem stays in the outdoor unit. Never expose a raw AT or APDU socket.
type modem struct {
	config     string
	key        string
	telnetAddr string
	host       string
	port       string
	allowAuth  bool
}

var _ hal.CardSession = (*modem)(nil)

func (*modem) ATR() []byte       { return nil }
func (*modem) Disconnect() error { return nil }

var (
	numberLine = regexp.MustCompile(`(?m)^[ \t]*([0-9]{14,16})[ \t]*$`)
	cardLine   = regexp.MustCompile(`(?mi)^[ \t]*\+CSIM:[ \t]*([0-9]+),[ \t]*"?([a-f0-9]+)"?[ \t]*$`)
	cardQuery  = regexp.MustCompile(`^AT\+CSIM=[0-9]+,"[0-9A-F]+"$`)
	oduHostRe  = regexp.MustCompile(`^[a-zA-Z0-9._-]+@[a-zA-Z0-9.:-]+$`)
	oduPortRe  = regexp.MustCompile(`^[0-9]{1,5}$`)
	errModem   = errors.New("modem read failed")
	errCard    = errors.New("invalid SIM response")
)

func stripTelnetIAC(raw []byte) []byte {
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == 0xFF && i+2 < len(raw) {
			i += 2
			continue
		}
		out = append(out, raw[i])
	}
	return out
}

func (m *modem) queryTelnet(ctx context.Context, at string) (string, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", m.telnetAddr)
	if err != nil {
		return "", fmt.Errorf("ODU telnet connect failed: %w", err)
	}
	defer conn.Close()

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}

	// Drain initial banner/prompt briefly.
	_ = conn.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	drain := make([]byte, 2048)
	_, _ = conn.Read(drain)

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}

	// Shell concatenation prevents the echoed command from matching literal markers.
	const beginMarker = "__JODU_AT_BEGIN__"
	const endMarker = "__JODU_AT_END__"
	line := "printf '__JODU_''AT_BEGIN__\\n'; /usr/bin/atcli '" + at + "'; printf '\\n__JODU_''AT_END__\\n'; exit\n"
	if _, err := io.WriteString(conn, line); err != nil {
		return "", err
	}

	var buf bytes.Buffer
	tmp := make([]byte, 4096)
	for {
		n, rerr := conn.Read(tmp)
		if n > 0 {
			buf.Write(tmp[:n])
			if bytes.Contains(buf.Bytes(), []byte(endMarker)) {
				break
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return "", rerr
		}
	}

	cleaned := strings.ReplaceAll(string(stripTelnetIAC(buf.Bytes())), "\r", "")
	startIdx := strings.Index(cleaned, beginMarker)
	endIdx := strings.Index(cleaned, endMarker)
	if startIdx < 0 || endIdx < 0 || endIdx <= startIdx+len(beginMarker) {
		return "", errModem
	}
	body := strings.TrimSpace(cleaned[startIdx+len(beginMarker) : endIdx])
	if !strings.HasSuffix(body, "\nOK") && body != "OK" {
		return "", errModem
	}
	return body, nil
}

func (m *modem) query(ctx context.Context, at string) (string, error) {
	allowed := at == "AT+CIMI" || at == "AT+CGSN" || at == "AT+CGDCONT?" ||
		at == `AT+CGDCONT=2,"IPV4V6","ims"` ||
		at == "AT+CGACT?" || at == "AT+CGACT=0,2" || at == "AT+CGACT=1,2" ||
		cardQuery.MatchString(at)
	if !allowed {
		return "", errors.New("unsupported modem operation")
	}
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	if m.telnetAddr != "" {
		var lastErr error
		for attempt := 0; attempt < 4; attempt++ {
			if attempt > 0 {
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-time.After(250 * time.Millisecond):
				}
			}
			body, err := m.queryTelnet(ctx, at)
			if err == nil {
				return body, nil
			}
			lastErr = err
		}
		return "", lastErr
	}
	dest := m.host
	if dest == "" {
		dest = "root@192.168.225.1"
	}
	port := m.port
	if port == "" {
		port = "22"
	}
	if !oduHostRe.MatchString(dest) || !oduPortRe.MatchString(port) {
		return "", errors.New("invalid ODU SSH destination")
	}
	cmd := "timeout -s KILL 10 flock -x /var/lock/jodu_atc.lock timeout -s KILL 6 sh -c 'if [ -x /sbin/lux_atc ]; then exec /sbin/lux_atc \"$1\"; else exec /usr/bin/atcli \"$1\"; fi' _ '" + at + "'"
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
		var ssh *exec.Cmd
		switch {
		case m.config != "" && m.key == "":
			ssh = exec.CommandContext(ctx, "ssh", "-F", m.config, "-p", port, "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=5", dest, cmd)
		case m.key != "" && m.config == "":
			// OpenWrt dbclient must already have a trusted entry in known_hosts.
			// No interactive prompt, no automatic acceptance of unknown host keys.
			ssh = exec.CommandContext(ctx, "dbclient", "-p", port, "-i", m.key, "-T", dest, cmd)
		default:
			return "", errors.New("choose an SSH config or a Dropbear key")
		}
		out, err := ssh.Output()
		if err != nil {
			lastErr = errors.New("ODU SSH or AT command failed")
			continue
		}
		body := strings.TrimSpace(strings.ReplaceAll(string(out), "\r", "\n"))
		if !strings.HasSuffix(body, "\nOK") {
			lastErr = errModem
			continue
		}
		return body, nil
	}
	return "", lastErr
}

func parseResponse(body string) ([]byte, byte, byte, error) {
	match := cardLine.FindStringSubmatch(body)
	if match == nil {
		return nil, 0, 0, errCard
	}
	n, err := strconv.Atoi(match[1])
	if err != nil || n < 4 || n > 516 || n != len(match[2]) {
		return nil, 0, 0, errCard
	}
	data, err := hex.DecodeString(match[2])
	if err != nil {
		return nil, 0, 0, errCard
	}
	end := len(data) - 2
	return data[:end], data[end], data[end+1], nil
}

func readable(p []byte) bool {
	if len(p) < 5 || p[0] != 0 {
		return false
	}
	switch p[1] {
	case 0xa4:
		return (p[2] == 0 || p[2] == 4) && (p[3] == 0 || p[3] == 4 || p[3] == 12) && int(p[4]) == len(p)-5 && p[4] >= 2 && p[4] <= 16
	case 0xb0, 0xb2, 0xc0:
		return len(p) == 5
	}
	return false
}

func normalAKA(p []byte) bool {
	return len(p) == 39 && p[0] == 0 && p[1] == 0x88 && p[2] == 0 && p[3] == 0x81 && p[4] == 34 && p[5] == 16 && p[22] == 16
}

func (m *modem) Transmit(ctx context.Context, p []byte) ([]byte, byte, byte, error) {
	if !readable(p) && !(m.allowAuth && normalAKA(p)) {
		return nil, 0, 0, errors.New("read-only SIM adapter refused command")
	}
	at := fmt.Sprintf("AT+CSIM=%d,\"%X\"", len(p)*2, p)
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, 0, 0, ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
		body, err := m.query(ctx, at)
		if err != nil {
			return nil, 0, 0, err
		}
		data, sw1, sw2, perr := parseResponse(body)
		if perr == nil && sw1 != 0x6F {
			return data, sw1, sw2, nil
		}
		if perr != nil && !errors.Is(perr, errCard) {
			return data, sw1, sw2, perr
		}
		if attempt == 3 {
			return data, sw1, sw2, perr
		}
	}
	return nil, 0, 0, errCard
}

type identity struct {
	imsi, imei, mcc, mnc, aid, smsc string
}

func (m *modem) number(ctx context.Context, at string) (string, error) {
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
		body, err := m.query(ctx, at)
		if err != nil {
			return "", err
		}
		if match := numberLine.FindStringSubmatch(body); match != nil {
			return match[1], nil
		}
	}
	return "", errModem
}

func safeError(stage string, err error) error {
	var sw *hal.SWError
	if errors.As(err, &sw) {
		return fmt.Errorf("%s failed (status %02X%02X)", stage, sw.SW1, sw.SW2)
	}
	if errors.Is(err, errCard) || errors.Is(err, errModem) {
		return fmt.Errorf("%s: %w", stage, err)
	}
	return fmt.Errorf("%s failed", stage)
}

func (m *modem) ensureIMSPDP(ctx context.Context) {
	cgd, err := m.query(ctx, "AT+CGDCONT?")
	if err == nil && !strings.Contains(strings.ToLower(cgd), `"ims"`) {
		_, _ = m.query(ctx, `AT+CGDCONT=2,"IPV4V6","ims"`)
		time.Sleep(1 * time.Second)
	}
	_, _ = m.query(ctx, "AT+CGACT=0,2")
	time.Sleep(1 * time.Second)
	if _, err := m.query(ctx, "AT+CGACT=1,2"); err == nil {
		fmt.Println("IMS PDP context 2 activated on ODU")
	}
	time.Sleep(2 * time.Second)
}

func (m *modem) inspect(ctx context.Context) (identity, error) {
	var id identity
	imsi, err := m.number(ctx, "AT+CIMI")
	if err != nil {
		return id, fmt.Errorf("subscriber query: %w", err)
	}
	id.imei, err = m.number(ctx, "AT+CGSN")
	if err != nil {
		return id, fmt.Errorf("device query: %w", err)
	}
	fmt.Println("ODU modem reachable over verified SSH")
	id.aid, err = usim.SelectADFUSIM(ctx, m)
	if err != nil {
		return id, safeError("USIM selection", err)
	}
	if !strings.HasPrefix(id.aid, usim.USIMAIDPrefix) {
		return id, errors.New("unexpected SIM application")
	}
	fmt.Println("USIM application selected")
	id.imsi, id.mcc, id.mnc, _, err = usim.ReadIMSIAndMNC(ctx, m)
	if err != nil {
		return id, safeError("SIM identity read", err)
	}
	if id.imsi != imsi {
		return id, errors.New("modem and SIM identities differ")
	}
	switch id.mcc {
	case "405":
		id.mnc = imsi[3:6]
	case "404":
		id.mnc = imsi[3:5]
	default:
		return id, errors.New("operator outside expected region")
	}
	fmt.Println("SIM identity matches modem, operator information available")
	if sc, readErr := usim.ReadSMSC(ctx, m); readErr == nil && regexp.MustCompile(`^\+?[0-9]{6,15}$`).MatchString(sc) {
		id.smsc = sc
		fmt.Println("SIM supplies an SMS service center")
	} else {
		fmt.Println("No usable SMS service center read from SIM")
	}
	return id, nil
}
