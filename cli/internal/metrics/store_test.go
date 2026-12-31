package metrics

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
)

func testPack() *intel.Pack {
	return &intel.Pack{
		PackVersion: "test-2026-12-31",
		Currency:    "USD",
		Models: map[string]intel.ModelSpec{
			"gpt-4o": {
				Provider:            "openai",
				Tier:                "flagship",
				InputPer1M:          2.50,
				OutputPer1M:         10.00,
				LosslessReplacement: "gpt-5.1",
			},
			"gpt-5.1": {
				Provider:    "openai",
				Tier:        "flagship",
				InputPer1M:  1.25,
				OutputPer1M: 5.00,
			},
		},
	}
}

func ptrStr(s string) *string { return &s }
func ptrInt(n int64) *int64   { return &n }

func TestStore_CountersCostAndRecommendations(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	store := NewStore(testPack(), Config{
		Window:    24 * time.Hour,
		MaxSeries: 10,
		Now:       func() time.Time { return now },
	})

	store.Record(event.Event{
		EventID:       "e1",
		TS:            now,
		AppID:         "billing-api",
		Agent:         ptrStr("invoice"),
		Provider:      "openai",
		Model:         "gpt-4o",
		TokensIn:      1_000_000,
		TokensOut:     100_000,
		TokensCached:  ptrInt(200_000),
		OutcomeStatus: ptrStr("success"),
	})
	store.Record(event.Event{
		EventID:       "e2",
		TS:            now,
		AppID:         "billing-api",
		Agent:         ptrStr("invoice"),
		Provider:      "openai",
		Model:         "gpt-4o",
		TokensIn:      1_000_000,
		TokensOut:     100_000,
		OutcomeStatus: ptrStr("error"),
	})

	var buf bytes.Buffer
	if err := store.WritePrometheus(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		`ashline_genai_calls_total{service="billing-api",agent="invoice",model="gpt-4o",provider="openai",status="ok"} 1`,
		`ashline_genai_calls_total{service="billing-api",agent="invoice",model="gpt-4o",provider="openai",status="error"} 1`,
		`ashline_genai_tokens_total{service="billing-api",agent="invoice",model="gpt-4o",provider="openai",type="input"} 1800000`,
		`ashline_genai_tokens_total{service="billing-api",agent="invoice",model="gpt-4o",provider="openai",type="cached"} 200000`,
		`ashline_genai_tokens_total{service="billing-api",agent="invoice",model="gpt-4o",provider="openai",type="output"} 200000`,
		`ashline_recommendation_monthly_savings_usd{service="billing-api",agent="invoice",model="gpt-4o",provider="openai",rule="ASH101",target="gpt-5.1",tier="1"}`,
		`ashline_intel_pack_info{pack_version="test-2026-12-31"} 1`,
		`ashline_series_overflow_total 0`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prometheus output missing %q\n---\n%s", want, out)
		}
	}
}

func TestStore_WindowExpiryAndOverflowCap(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	store := NewStore(testPack(), Config{
		Window:    2 * time.Hour,
		MaxSeries: 2,
		Now:       func() time.Time { return now },
	})

	for i := 0; i < 4; i++ {
		store.Record(event.Event{
			EventID:  fmt.Sprintf("e%d", i),
			TS:       now,
			AppID:    fmt.Sprintf("svc-%d", i),
			Provider: "openai",
			Model:    "gpt-4o",
			TokensIn: 1000,
		})
	}

	// Advance past window so recommendation buckets expire.
	now = now.Add(3 * time.Hour)
	var buf bytes.Buffer
	if err := store.WritePrometheus(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, `ashline_series_overflow_total 2`) {
		t.Errorf("expected overflow total 2, got:\n%s", out)
	}
	if !strings.Contains(out, `service="other",agent="",model="other",provider="other"`) {
		t.Errorf("expected overflow series folded into other, got:\n%s", out)
	}
	if strings.Contains(out, `rule="ASH101"`) {
		t.Errorf("expected expired window recommendations to disappear, got:\n%s", out)
	}
}

func TestStore_ConcurrentRecordAndScrape(t *testing.T) {
	store := NewStore(testPack(), Config{Window: 24 * time.Hour, MaxSeries: 100})
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				store.Record(event.Event{
					EventID:   fmt.Sprintf("g%d-i%d", id, i),
					AppID:     fmt.Sprintf("svc-%d", id),
					Provider:  "openai",
					Model:     "gpt-4o",
					TokensIn:  500,
					TokensOut: 100,
				})
				if i%10 == 0 {
					var buf bytes.Buffer
					_ = store.WritePrometheus(&buf)
				}
			}
		}(g)
	}
	wg.Wait()
	var buf bytes.Buffer
	if err := store.WritePrometheus(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "ashline_genai_cost_usd_total") {
		t.Fatal("expected cost metric in output")
	}
}
