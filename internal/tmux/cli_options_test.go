package tmux

import "testing"

func TestCLIOptions(t *testing.T) {
	tests := []struct {
		name                     string
		envServer, envConfig     string
		fileServer, fileConfig   string
		wantServer, wantConfPath string
	}{
		{"defaults", "", "", "", "", "amux", "/dev/null"},
		{"config file", "", "", " file-srv ", "/file.conf", "file-srv", "/file.conf"},
		{"environment wins", "env-srv", "/env.conf", "file-srv", "/file.conf", "env-srv", "/env.conf"},
		{"each setting falls back alone", "env-srv", " ", "file-srv", "/file.conf", "env-srv", "/file.conf"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AMUX_TMUX_SERVER", tt.envServer)
			t.Setenv("AMUX_TMUX_CONFIG", tt.envConfig)
			// The user's own server must never leak in, in either form.
			t.Setenv("TMUX", "/tmp/tmux-501/default,1,0")
			got := CLIOptions(tt.fileServer, tt.fileConfig)
			if got.ServerName != tt.wantServer || got.ConfigPath != tt.wantConfPath {
				t.Fatalf("CLIOptions = %q, %q; want %q, %q", got.ServerName, got.ConfigPath, tt.wantServer, tt.wantConfPath)
			}
		})
	}
}
