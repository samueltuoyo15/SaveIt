package main

import "testing"

func TestComputeConcurrencyLimits(t *testing.T) {
	tests := []struct {
		name      string
		limitMB   int64
		potLocal  bool
		wantDL    int
		wantInfo  int
		wantLowMM bool
	}{
		{
			name:      "unknown limit falls back to defaults",
			limitMB:   0,
			potLocal:  true,
			wantDL:    2,
			wantInfo:  2,
			wantLowMM: false,
		},
		{
			name:      "512MB with local POT respects minimum budget",
			limitMB:   512,
			potLocal:  true,
			wantDL:    1,
			wantInfo:  1,
			wantLowMM: true,
		},
		{
			name:      "1024MB with local POT stays within budget",
			limitMB:   1024,
			potLocal:  true,
			wantDL:    2,
			wantInfo:  1,
			wantLowMM: false,
		},
		{
			name:      "1024MB without local POT reclaims 160MB for an extra slot",
			limitMB:   1024,
			potLocal:  false,
			wantDL:    3,
			wantInfo:  1,
			wantLowMM: false,
		},
		{
			name:      "2048MB with local POT splits 1/3 info and 2/3 downloads",
			limitMB:   2048,
			potLocal:  true,
			wantDL:    6,
			wantInfo:  3,
			wantLowMM: false,
		},
		{
			name:      "4096MB caps total budget at 12",
			limitMB:   4096,
			potLocal:  true,
			wantDL:    8,
			wantInfo:  4,
			wantLowMM: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dl, info, low := computeConcurrencyLimits(tc.limitMB, tc.potLocal)
			if dl != tc.wantDL || info != tc.wantInfo || low != tc.wantLowMM {
				t.Fatalf("computeConcurrencyLimits(%d, %v) = (%d, %d, %v), want (%d, %d, %v)",
					tc.limitMB, tc.potLocal, dl, info, low, tc.wantDL, tc.wantInfo, tc.wantLowMM)
			}
		})
	}
}

func TestLocalPOTEnabled(t *testing.T) {
	t.Run("default enabled", func(t *testing.T) {
		t.Setenv("YTDLP_POT_DISABLED", "")
		t.Setenv("YTDLP_POT_URL", "")
		if !localPOTEnabled() {
			t.Fatal("expected localPOTEnabled() to be true by default")
		}
	})

	t.Run("disabled by YTDLP_POT_DISABLED", func(t *testing.T) {
		t.Setenv("YTDLP_POT_DISABLED", "true")
		t.Setenv("YTDLP_POT_URL", "")
		if localPOTEnabled() {
			t.Fatal("expected localPOTEnabled() to be false when YTDLP_POT_DISABLED=true")
		}
	})

	t.Run("disabled when external YTDLP_POT_URL is set", func(t *testing.T) {
		t.Setenv("YTDLP_POT_DISABLED", "")
		t.Setenv("YTDLP_POT_URL", "http://pot:4416")
		if localPOTEnabled() {
			t.Fatal("expected localPOTEnabled() to be false when YTDLP_POT_URL is set")
		}
	})
}
