package sipserver

import (
	"jodu51642-openwrt/internal/config"
	"jodu51642-openwrt/internal/ims/media"
	"jodu51642-openwrt/internal/ims/ua"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestJioEarlyUpdate(t *testing.T) {
	srv := newLocalSIPAuthTestServer(t, nil)
	defer srv.Close()
	line := config.LineConfig{ID: "sim", JioODU: true}
	srv.jioEarlyMedia["early"] = earlyMedia{line.ID, netip.MustParseAddr("192.0.2.2"), 30124}
	req := &ua.Message{Method: "UPDATE", RequestURI: "sip:test@example.invalid"}
	req.AddHeader("Call-ID", "early")
	req.AddHeader("Session-Expires", "1800")
	req.AddHeader("CSeq", "3 UPDATE")
	req.AddHeader("Content-Type", "application/sdp")
	req.Body = []byte(media.BuildIMSSDP(netip.MustParseAddr("192.0.2.1"), 5010, 98, true))
	var resp *ua.Message
	send := func(r *ua.Message) error { resp = r; return nil }
	srv.HandleInboundIMSRequest(line, nil, req, send)
	if resp == nil || resp.StatusCode != 200 || resp.Header("Content-Type") != "application/sdp" ||
		resp.Header("Session-Expires") != "1800;refresher=uac" {
		t.Fatal("missing UPDATE answer")
	}
	sdp, err := media.ParseSDP(string(resp.Body))
	if err != nil || sdp.Addr.String() != "192.0.2.2" || sdp.Port != 30124 || sdp.AMRPayload != 98 || !sdp.OctetAligned {
		t.Fatal("media allocation mismatch")
	}
	req.SetHeader("Call-ID", "other")
	srv.HandleInboundIMSRequest(line, nil, req, send)
	if resp.StatusCode != 488 || len(resp.Body) > 0 {
		t.Fatal("unrelated media was answered")
	}
	req.Body = nil
	srv.HandleInboundIMSRequest(line, nil, req, send)
	if resp.StatusCode != 200 || len(resp.Body) > 0 {
		t.Fatal("session refresh failed")
	}
}
func TestPhoneOnlyReceivesOwnTexts(t *testing.T) {
	srv := newLocalSIPAuthTestServer(t, nil)
	defer srv.Close()
	p := newCapturePeer()
	line := config.LineConfig{ID: "sim", JioODU: true}
	req := newRegisterRequest("phone", "local")
	srv.handleLocalRegister(p, line, "phone", req)
	if srv.ForwardText("other", "phone", "sender", "test") || srv.ForwardText("sim", "other", "sender", "test") {
		t.Fatal("wrong account")
	}
	if !srv.ForwardText("sim", "phone", "EXAMPLE", "hello नमस्ते") {
		t.Fatal("message did not reach local client")
	}
	msg := p.lastResponse()
	if msg.Method != "MESSAGE" || string(msg.Body) != "hello नमस्ते" || !strings.Contains(msg.Header("From"), "EXAMPLE@") {
		t.Fatal("invalid handset SIP message")
	}
	srv.contacts["phone"].UpdatedAt = time.Now().Add(-6 * time.Minute)
	if srv.ForwardText("sim", "phone", "sender", "test") {
		t.Fatal("stale account")
	}
	srv.handleLocalRegister(p, line, "phone", req)
	req.SetHeader("Contact", "<sip:phone@127.0.0.1:5070>;expires=0;transport=udp")
	srv.handleLocalRegister(p, line, "phone", req)
	if srv.ForwardText("sim", "phone", "sender", "test") {
		t.Fatal("logged-out account")
	}
}
