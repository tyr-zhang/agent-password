package daemon

import (
	"testing"
	"time"
)

func TestParseUnlockDuration(t *testing.T) {
	hard := time.Hour
	tests := []struct {
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{"", 0, false},
		{"30m", 30 * time.Minute, false},
		{"1h", hard, false},
		{"1h1s", 0, true},
		{"0", 0, true},
		{"-1s", 0, true},
		{"garbage", 0, true},
	}
	for _, tc := range tests {
		got, err := parseUnlockDuration(tc.raw, hard)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("parseUnlockDuration(%q) = %v, %v; want %v, error=%v", tc.raw, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("AGENT_PWD_IDLE_TIMEOUT", "12h")
	t.Setenv("AGENT_PWD_HARD_TIMEOUT", "36h")
	t.Setenv("AGENT_PWD_CONFIRM_TTL", "10m")
	t.Setenv("AGENT_PWD_FILL_TTL", "120s")
	cfg := ConfigFromEnv()
	if cfg.IdleTimeout != 12*time.Hour || cfg.HardTimeout != 36*time.Hour ||
		cfg.ConfirmTTL != 10*time.Minute || cfg.FillTTL != 120*time.Second {
		t.Fatalf("env overrides not applied: %+v", cfg)
	}

	t.Setenv("AGENT_PWD_IDLE_TIMEOUT", "garbage")
	t.Setenv("AGENT_PWD_HARD_TIMEOUT", "1h")
	cfg = ConfigFromEnv()
	if cfg.IdleTimeout != DefaultConfig().IdleTimeout {
		t.Fatalf("invalid duration was accepted: %+v", cfg)
	}
	if cfg.HardTimeout < cfg.IdleTimeout {
		t.Fatalf("hard timeout was not clamped: %+v", cfg)
	}
}
