package boot

import "testing"

func TestParseSystemdUnitState(t *testing.T) {
	cases := []struct {
		name     string
		out      string
		wantDown bool
		wantMsg  string
	}{
		{
			name:     "active",
			out:      "ActiveState=active\nResult=success\n",
			wantDown: false,
		},
		{
			name:     "activating",
			out:      "ActiveState=activating\nResult=success\n",
			wantDown: false,
		},
		{
			name:     "reloading",
			out:      "ActiveState=reloading\nResult=success\n",
			wantDown: false,
		},
		{
			name:     "deactivating",
			out:      "ActiveState=deactivating\nResult=success\n",
			wantDown: false,
		},
		{
			name:     "failed with result",
			out:      "Result=exit-code\nActiveState=failed\n",
			wantDown: true,
			wantMsg:  "systemd unit demo.service failed (exit-code)",
		},
		{
			name:     "failed without specific result",
			out:      "ActiveState=failed\nResult=success\n",
			wantDown: true,
			wantMsg:  "systemd unit demo.service failed",
		},
		{
			name:     "inactive transient unit gone",
			out:      "Result=success\nActiveState=inactive\n",
			wantDown: true,
			wantMsg:  "systemd unit demo.service is inactive",
		},
		{
			name:     "empty output",
			out:      "",
			wantDown: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg, down := parseSystemdUnitState("demo.service", tc.out)
			if down != tc.wantDown || msg != tc.wantMsg {
				t.Fatalf("got (%q, %v), want (%q, %v)", msg, down, tc.wantMsg, tc.wantDown)
			}
		})
	}
}
