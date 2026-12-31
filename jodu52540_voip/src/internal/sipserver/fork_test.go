package sipserver

import (
	"net"
	"strings"
	"testing"

	"jodu51642-openwrt/internal/config"
	"jodu51642-openwrt/internal/ims/ua"
)

func TestMultiDeviceRegisterAndSMS(t *testing.T) {
	s := newLocalSIPAuthTestServerWithConfig(t, func(c *config.Config) {
		c.SIP.ListenUDP = ""
		c.SIP.ListenTCP = ""
		c.SIP.ListenTLS = ""
		c.SIP.RoutingMode = "account"
		c.Lines = []config.LineConfig{{
			ID:     "jio-1",
			Name:   "Jio",
			JioODU: true,
			SIPAccounts: []config.SIPAccount{{
				Username: "phone",
				Password: testSIPPassword,
			}},
		}}
	})
	line := s.cfgMgr.Snapshot().Lines[0]

	p1 := &capturePeer{
		local:   &net.UDPAddr{IP: net.ParseIP("192.168.1.1"), Port: 5060},
		remote:  &net.UDPAddr{IP: net.ParseIP("192.168.1.10"), Port: 5060},
		network: "udp",
	}
	p2 := &capturePeer{
		local:   &net.UDPAddr{IP: net.ParseIP("192.168.1.1"), Port: 5060},
		remote:  &net.UDPAddr{IP: net.ParseIP("192.168.1.11"), Port: 5062},
		network: "udp",
	}

	reg1 := newRegisterRequest("phone", "reg-1")
	reg1.SetHeader("Contact", "<sip:phone-kIRp1fE2lJwZW85@192.168.1.10:5060>")
	s.handleLocalRegister(p1, line, "phone", reg1)

	reg2 := newRegisterRequest("phone", "reg-2")
	reg2.SetHeader("Contact", "<sip:phone@192.168.1.11:5062>")
	s.handleLocalRegister(p2, line, "phone", reg2)

	s.mu.RLock()
	active, _, _ := s.activeLineContactsLocked(line)
	s.mu.RUnlock()
	if len(active) != 2 {
		t.Fatalf("expected 2 active devices for same username, got %d", len(active))
	}

	if !s.ForwardText("jio-1", "phone", "198", "Hello family") {
		t.Fatal("ForwardText returned false")
	}
	if p1.lastResponse().Method != "MESSAGE" || string(p1.lastResponse().Body) != "Hello family" || !strings.Contains(p1.lastResponse().RequestURI, "phone-kIRp1fE2lJwZW85@") {
		t.Fatalf("expected SMS MESSAGE to ContactUser on device 1, got %v", p1.lastResponse())
	}
	if p2.lastResponse().Method != "MESSAGE" || string(p2.lastResponse().Body) != "Hello family" {
		t.Fatalf("expected SMS MESSAGE on device 2, got %v", p2.lastResponse())
	}

	// Unregister only device 1; device 2 must stay active.
	unreg1 := newRegisterRequest("phone", "unreg-1")
	unreg1.SetHeader("Expires", "0")
	unreg1.SetHeader("Contact", "<sip:phone@192.168.1.10:5060>")
	s.handleLocalRegister(p1, line, "phone", unreg1)

	s.mu.RLock()
	active, _, _ = s.activeLineContactsLocked(line)
	s.mu.RUnlock()
	if len(active) != 1 || peerLogAddr(active[0].Peer) != "192.168.1.11:5062" {
		t.Fatalf("expected only device 2 to remain active, got %d", len(active))
	}
}

func TestForkCancelAndDecline(t *testing.T) {
	s := newLocalSIPAuthTestServerWithConfig(t, func(c *config.Config) {
		c.SIP.ListenUDP = ""
		c.SIP.ListenTCP = ""
		c.SIP.ListenTLS = ""
		c.SIP.RoutingMode = "account"
		c.Lines = []config.LineConfig{{
			ID:     "jio-1",
			Name:   "Jio",
			JioODU: true,
		}}
	})

	p1 := &capturePeer{
		local:   &net.UDPAddr{IP: net.ParseIP("192.168.1.1"), Port: 5060},
		remote:  &net.UDPAddr{IP: net.ParseIP("192.168.1.10"), Port: 5060},
		network: "udp",
	}
	p2 := &capturePeer{
		local:   &net.UDPAddr{IP: net.ParseIP("192.168.1.1"), Port: 5060},
		remote:  &net.UDPAddr{IP: net.ParseIP("192.168.1.11"), Port: 5062},
		network: "udp",
	}

	imsReq := &ua.Message{Method: "INVITE"}
	imsReq.AddHeader("Call-ID", "ims-fork-1")
	imsReq.AddHeader("From", "<sip:198@ims>;tag=a")
	imsReq.AddHeader("To", "<sip:me@ims>")
	imsReq.AddHeader("Via", "SIP/2.0/UDP ims:5060;branch=z9hG4bKims")
	imsReq.AddHeader("CSeq", "1 INVITE")

	imsReplied := false
	replyFn := func(m *ua.Message) error {
		imsReplied = true
		return nil
	}

	leg1 := &activeCall{
		LineID:          "jio-1",
		Direction:       "in",
		IMSCallID:       "ims-fork-1",
		LANCallID:       "lan-1",
		LANFrom:         "<sip:198@ims>;tag=l1",
		LANTo:           "<sip:phone@192.168.1.1>",
		LANPeer:         p1,
		LANBranch:       "z9hG4bKleg1",
		PendingIMSReq:   imsReq,
		PendingIMSReply: replyFn,
	}
	leg2 := &activeCall{
		LineID:          "jio-1",
		Direction:       "in",
		IMSCallID:       "ims-fork-1",
		LANCallID:       "lan-2",
		LANFrom:         "<sip:198@ims>;tag=l2",
		LANTo:           "<sip:phone@192.168.1.1>",
		LANPeer:         p2,
		LANBranch:       "z9hG4bKleg2",
		PendingIMSReq:   imsReq,
		PendingIMSReply: replyFn,
	}
	s.callsByLAN["lan-1"] = leg1
	s.callsByLAN["lan-2"] = leg2
	s.callsByIMS["ims-fork-1"] = leg1
	s.pendingForks["ims-fork-1"] = []*activeCall{leg1, leg2}

	// Device 1 declines: IMS must NOT get 486 yet because device 2 is still ringing.
	decline1 := ua.BuildResponseFor(imsReq, 486, "Busy Here")
	decline1.SetHeader("Call-ID", "lan-1")
	s.handleLocalSIPResponse(decline1)
	if imsReplied {
		t.Fatal("IMS received 486 even though leg 2 was still ringing")
	}

	// IMS cancels before device 2 answers: device 2 must receive CANCEL with its exact Via branch.
	s.teardownCallFromIMS("ims-fork-1")
	last2 := p2.lastResponse()
	if last2 == nil || last2.Method != "CANCEL" {
		t.Fatalf("expected CANCEL on leg 2, got %v", last2)
	}
	if via := last2.Header("Via"); !strings.Contains(via, "z9hG4bKleg2") {
		t.Fatalf("CANCEL Via branch mismatch: %q", via)
	}
}

func TestExtractSIPDisplayName(t *testing.T) {
	if got := extractSIPDisplayName(`"RISHABH KUMAR" <sip:+919576735841@ims.mnc874.mcc405.3gppnetwork.org>`); got != "RISHABH KUMAR" {
		t.Fatalf("got %q", got)
	}
	if got := extractSIPDisplayName(`Alice <sip:alice@example.com>;tag=1`); got != "Alice" {
		t.Fatalf("got %q", got)
	}
	if got := extractSIPDisplayName(`<sip:+919576735841@ims.example>`); got != "" {
		t.Fatalf("expected empty, got %q", got)
	}
}
