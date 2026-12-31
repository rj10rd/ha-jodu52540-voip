package sipserver

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"jodu51642-openwrt/internal/ims/media"
	"jodu51642-openwrt/internal/ims/ua"
)

type earlyMedia struct {
	line string
	ip   netip.Addr
	port uint16
}

var (
	expiresZero = regexp.MustCompile("(?i);[ \t]*expires[ \t]*=[ \t]*0([ \t]*;|[ \t]*$)")
	smsSender   = regexp.MustCompile("^[+a-zA-Z0-9_.-]{1,40}$")
	amrOffer    = regexp.MustCompile("(?mi)^a=rtpmap:[0-9]+[ \t]+AMR/8000([/ \r\n]|$)")
)

func isUnregister(req *ua.Message) bool {
	return strings.TrimSpace(req.Header("Expires")) == "0" || expiresZero.MatchString(req.Header("Contact"))
}

// A body-carrying UPDATE may arrive after 183, before the original INVITE
// transaction completes. Answer on the original local RTP allocation.
func (s *Server) answerEarlyUpdate(lineID string, req *ua.Message) *ua.Message {
	s.mu.RLock()
	alloc, exists := s.jioEarlyMedia[req.CallID()]
	s.mu.RUnlock()
	if !exists || alloc.line != lineID {
		return ua.BuildResponseFor(req, 488, "Not Acceptable Here")
	}
	offer, err := media.ParseSDP(string(req.Body))
	if err != nil || !amrOffer.Match(req.Body) {
		return ua.BuildResponseFor(req, 488, "Not Acceptable Here")
	}
	resp := ua.BuildResponseFor(req, 200, "OK")
	resp.SetHeader("Content-Type", "application/sdp")
	resp.Body = []byte(media.BuildIMSSDPAnswer(alloc.ip, alloc.port, offer))
	return resp
}

// Forward a received text to all currently authenticated SIP contacts for the
// given user/line. Returning true means at least one datagram was written, not
// that every handset acknowledged it.
func (s *Server) ForwardText(lineID, user, sender, body string) bool {
	if body == "" || len(body) > 8192 {
		return false
	}
	var targets []*registeredContact
	seen := make(map[string]struct{})
	add := func(ct *registeredContact) {
		if ct == nil || ct.LineID != lineID || ct.Username != user || time.Since(ct.UpdatedAt) >= 300*time.Second {
			return
		}
		k := contactKey(ct.Username, ct.Peer)
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		targets = append(targets, ct)
	}
	s.mu.RLock()
	for _, ct := range s.deviceContacts {
		add(ct)
	}
	add(s.contacts[user])
	s.mu.RUnlock()
	if len(targets) == 0 {
		return false
	}
	if !smsSender.MatchString(sender) {
		sender = "unknown"
	}
	ip := s.advertisedIP()
	sent := false
	for _, ct := range targets {
		targetUser := ct.ContactUser
		if targetUser == "" {
			targetUser = ct.Username
		}
		uri := peerTargetURI(ct.Peer, targetUser)
		if uri == "" {
			continue
		}
		msg := &ua.Message{Method: "MESSAGE", RequestURI: uri, Body: []byte(body)}
		msg.AddHeader("Via", peerViaHeader(ct.Peer, ip, ua.NewBranch()))
		msg.AddHeader("Max-Forwards", "70")
		msg.AddHeader("From", fmt.Sprintf("%q <sip:%s@%s>;tag=%s", sender, sender, ip, ua.RandomHex(6)))
		msg.AddHeader("To", fmt.Sprintf("<sip:%s@%s>", ct.Username, ip))
		msg.AddHeader("Call-ID", "sms-"+ua.RandomHex(12)+"@"+ip)
		msg.AddHeader("CSeq", "1 MESSAGE")
		msg.AddHeader("Content-Type", "text/plain; charset=utf-8")
		if ct.Peer.WriteMessage(msg) == nil {
			sent = true
		}
	}
	return sent
}
