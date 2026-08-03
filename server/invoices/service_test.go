package invoices

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HappyTobi/evcc-cos/server/charger"
)

type fakeSource struct {
	periods []string
}

func (f *fakeSource) Name() string                                   { return "warp" }
func (f *fakeSource) Status(context.Context) (charger.Status, error) { return charger.Status{}, nil }
func (f *fakeSource) Enabled(context.Context) (bool, error)          { return false, nil }
func (f *fakeSource) Enable(context.Context, bool, string) error     { return nil }
func (f *fakeSource) MaxCurrent(context.Context, int) error          { return nil }
func (f *fakeSource) Invoice(_ context.Context, from, to time.Time) ([]byte, error) {
	f.periods = append(f.periods, from.Format("2006-01-02")+"/"+to.Format("2006-01-02"))
	return []byte("%PDF native"), nil
}

func TestCheckJanuaryCreatesPreviousDecemberOnce(t *testing.T) {
	root := t.TempDir()
	source := &fakeSource{}
	service := New(root, map[string]charger.Charger{"warp": source}, slog.Default())
	now := time.Date(2026, time.January, 19, 8, 0, 0, 0, time.UTC)

	if err := service.Check(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if err := service.Check(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if len(source.periods) != 1 || source.periods[0] != "2025-12-01/2025-12-31" {
		t.Fatalf("periods = %v", source.periods)
	}
	path := root + "/2025/12/warp/invoice-12.pdf"
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "%PDF native" {
		t.Errorf("invoice = %q", body)
	}

	listed, err := service.Store().List()
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Year != 2025 || listed[0].Month != 12 || listed[0].Charger != "warp" {
		t.Errorf("listed = %+v", listed)
	}
}

func TestCheckCreatesMissingCompletedMonthsForRunningYear(t *testing.T) {
	root := t.TempDir()
	source := &fakeSource{}
	service := New(root, map[string]charger.Charger{"warp": source}, slog.Default())
	existing := filepath.Join(root, "2026", "01", "warp")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existing, "invoice-01.pdf"), []byte("%PDF existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := service.Check(context.Background(), time.Date(2026, time.August, 2, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"2026-02-01/2026-02-28",
		"2026-03-01/2026-03-31",
		"2026-04-01/2026-04-30",
		"2026-05-01/2026-05-31",
		"2026-06-01/2026-06-30",
		"2026-07-01/2026-07-31",
	}
	if len(source.periods) != len(want) {
		t.Fatalf("periods = %v, want %v", source.periods, want)
	}
	for i := range want {
		if source.periods[i] != want[i] {
			t.Errorf("period[%d] = %q, want %q", i, source.periods[i], want[i])
		}
	}
	if _, err := os.Stat(filepath.Join(root, "2026", "08", "warp", "invoice-08.pdf")); !os.IsNotExist(err) {
		t.Errorf("current month invoice must not exist: %v", err)
	}
}

func TestMonthEndUsesLastCalendarDay(t *testing.T) {
	tests := []struct {
		start string
		want  string
	}{
		{start: "2024-02-01", want: "2024-02-29"},
		{start: "2026-02-01", want: "2026-02-28"},
		{start: "2026-04-01", want: "2026-04-30"},
		{start: "2026-07-01", want: "2026-07-31"},
		{start: "2025-12-01", want: "2025-12-31"},
	}
	for _, test := range tests {
		t.Run(test.start, func(t *testing.T) {
			start, err := time.ParseInLocation("2006-01-02", test.start, time.Local)
			if err != nil {
				t.Fatal(err)
			}
			if got := monthEnd(start).Format("2006-01-02"); got != test.want {
				t.Errorf("monthEnd(%s) = %s, want %s", test.start, got, test.want)
			}
		})
	}
}

func TestStoreOpenRejectsSymlinkOutsideRoot(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.pdf")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "2026", "07", "warp")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "invoice-07.pdf")); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(root).Open(2026, 7, "warp"); err == nil {
		t.Fatal("expected symlink escape to be rejected")
	}
}
