package daemon

import "testing"

func TestCompleteCommandInput(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"sou", "source-file "},
		{"ren", "rename-"},
		{"clear", "clear-history "},
		{"set -g hist", "set -g history-limit "},
		{"set -g sta", "set -g status"},
		{"set active", "set active-border "},
		{"show-options pre", "show-options prefix"},
		{"unknowncmd", "unknowncmd"},
	}
	for _, tc := range cases {
		if got := completeCommandInput(tc.in); got != tc.want {
			t.Errorf("completeCommandInput(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRecordCommandHistoryDedupAndCap(t *testing.T) {
	cc := &clientConn{}
	recordCommandHistoryLocked(cc, "source-file")
	recordCommandHistoryLocked(cc, "source-file") // consecutive duplicate ignored
	if len(cc.cmdHist) != 1 {
		t.Fatalf("len(cmdHist) = %d, want 1", len(cc.cmdHist))
	}
	for i := range maxCommandHistory + 10 {
		recordCommandHistoryLocked(cc, string(rune('a'+i%26))+string(rune('0'+i%10)))
	}
	if len(cc.cmdHist) != maxCommandHistory {
		t.Fatalf("len(cmdHist) = %d, want cap %d", len(cc.cmdHist), maxCommandHistory)
	}
}
