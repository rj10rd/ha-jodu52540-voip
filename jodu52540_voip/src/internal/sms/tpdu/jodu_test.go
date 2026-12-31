package tpdu

import (
	"strings"
	"testing"
)

func TestRequestedReports(t *testing.T) {
	for _, text := range []string{"the test", strings.Repeat("नमस्ते", 30), strings.Repeat("text", 50)} {
		for _, reports := range []bool{false, true} {
			frames, _, err := EncodeOutboundWithReport("+15550100", "+15550121", text, 1, 2, reports)
			if err != nil || len(frames) == 0 {
				t.Fatal("no test frames")
			}
			for _, rp := range frames {
				flags := rp[5+int(rp[3])]
				if (flags&0x20 != 0) != reports {
					t.Fatal("wrong report bit")
				}
			}
		}
	}
}
