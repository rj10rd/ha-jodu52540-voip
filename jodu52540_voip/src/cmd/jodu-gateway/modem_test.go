package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestReadOnlyProbe(t *testing.T) {
	allowed := [][]byte{{0, 0xa4, 0, 4, 2, 0x3f, 0}, {0, 0xb0, 0, 0, 9}, {0, 0xb2, 1, 4, 0x20}, {0, 0xc0, 0, 0, 9}}
	for _, cmd := range allowed {
		if !readable(cmd) {
			t.Fatal("read was refused")
		}
	}
	challenge := make([]byte, 39)
	copy(challenge, []byte{0, 0x88, 0, 0x81, 34, 16})
	challenge[22] = 16
	if !normalAKA(challenge) {
		t.Fatal("invalid test vector")
	}
	var m modem
	for _, cmd := range [][]byte{nil, {0, 0xa4, 0, 4, 6, 0x3f, 0}, {0, 0xd6, 0, 0, 1, 1}, {0, 0x20, 0, 1, 0}, {0, 0x24, 0, 1, 0}, challenge} {
		if readable(cmd) {
			t.Fatal("unsafe probe operation permitted")
		}
		_, _, _, err := m.Transmit(context.Background(), cmd)
		if err == nil || !strings.Contains(err.Error(), "refused") {
			t.Fatal("probe must refuse before transport")
		}
	}
	if _, err := m.query(context.Background(), "AT+CGACT=0,2"); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatal("modem write was allowed")
	}
}

func TestSIMReply(t *testing.T) {
	b, s1, s2, err := parseResponse("Result:\n+CSIM: 8,\"Aa009000\"\n\nOK")
	if err != nil || len(b) != 2 || b[0] != 0xaa || s1 != 0x90 || s2 != 0 {
		t.Fatal("valid response refused")
	}
	for _, s := range []string{"ERROR", "+CSIM: 4,00", "+CSIM: 3,010", "+CSIM: 4,GG00", "+CSIM: 6,9000"} {
		if _, _, _, err := parseResponse(s); err == nil {
			t.Fatal("invalid response accepted")
		}
	}
	if strings.Contains(safeError("probe", errors.New("private")).Error(), "private") {
		t.Fatal("error exposes modem output")
	}
}
