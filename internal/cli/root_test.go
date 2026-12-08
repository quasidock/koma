package cli

import (
	"slices"
	"testing"
)

func TestRouteArgs(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantKind  RouteKind
		wantSub   []string
		wantNoAut bool
		wantHome  string
		wantCfg   string
		wantErr   bool
	}{
		{
			name:     "empty args shows root help",
			args:     nil,
			wantKind: RouteCobra,
			wantSub:  []string{"--help"},
		},
		{
			name:     "root version flag",
			args:     []string{"--version"},
			wantKind: RouteCobra,
			wantSub:  []string{"version"},
		},
		{
			name:     "reserved daemon start",
			args:     []string{"daemon", "start", "--foreground"},
			wantKind: RouteCobra,
			wantSub:  []string{"daemon", "start", "--foreground"},
		},
		{
			name:      "prefix flags before reserved command",
			args:      []string{"--koma-home", `C:\tmp\kh`, "--no-auto-start", "doctor", "--json"},
			wantKind:  RouteCobra,
			wantSub:   []string{"doctor", "--json"},
			wantNoAut: true,
			wantHome:  `C:\tmp\kh`,
		},
		{
			name:     "top-level nerdctl run proxy preserves all flags",
			args:     []string{"run", "--rm", "-it", "-p", "8080:80", "alpine", "sh"},
			wantKind: RouteNerdctlProxy,
			wantSub:  []string{"run", "--rm", "-it", "-p", "8080:80", "alpine", "sh"},
		},
		{
			name:     "container start/stop/logs proxy to nerdctl without collision",
			args:     []string{"logs", "-f", "my-container"},
			wantKind: RouteNerdctlProxy,
			wantSub:  []string{"logs", "-f", "my-container"},
		},
		{
			name:      "leading nerdctl flag -n proxies verbatim",
			args:      []string{"--koma-config=custom.toml", "-n", "k8s.io", "ps", "-a"},
			wantKind:  RouteNerdctlProxy,
			wantSub:   []string{"-n", "k8s.io", "ps", "-a"},
			wantCfg:   "custom.toml",
		},
		{
			name:     "explicit ctr command routes to cobra passthrough",
			args:     []string{"ctr", "-n", "default", "images", "ls"},
			wantKind: RouteCobra,
			wantSub:  []string{"ctr", "-n", "default", "images", "ls"},
		},
		{
			name:    "missing value for --koma-home errors",
			args:    []string{"--koma-home"},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RouteArgs(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Kind != tc.wantKind {
				t.Errorf("Kind = %v, want %v", got.Kind, tc.wantKind)
			}
			if !slices.Equal(got.SubArgs, tc.wantSub) {
				t.Errorf("SubArgs = %#v, want %#v", got.SubArgs, tc.wantSub)
			}
			if got.Global.NoAutoStart != tc.wantNoAut {
				t.Errorf("NoAutoStart = %v, want %v", got.Global.NoAutoStart, tc.wantNoAut)
			}
			if got.Global.KomaHome != tc.wantHome {
				t.Errorf("KomaHome = %q, want %q", got.Global.KomaHome, tc.wantHome)
			}
			if got.Global.ConfigPath != tc.wantCfg {
				t.Errorf("ConfigPath = %q, want %q", got.Global.ConfigPath, tc.wantCfg)
			}
		})
	}
}
