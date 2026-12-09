package sparkplug

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/runtime"
)

// A command to a pair's new leader before its takeover (#1788) is refused
// with a reason that says to send it again, not "the write failed".
func TestWriteRefusalBeforeTheTakeoverSaysSendAgain(t *testing.T) {
	if got := writeRefusal(runtime.ErrTakeoverPending); !strings.Contains(got, "send the command again") {
		t.Fatalf("reason %q", got)
	}
}
