package invoices

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/HappyTobi/evcc-cos/server/charger"
)

// Service collects and persists missing monthly invoices.
type Service struct {
	store    *Store
	chargers map[string]charger.Charger
	logger   *slog.Logger
	checkMu  sync.Mutex
}

func New(root string, chargers map[string]charger.Charger, logger *slog.Logger) *Service {
	return &Service{
		store: NewStore(root), chargers: chargers, logger: logger,
	}
}

func (s *Service) Store() *Store { return s.store }

// Run checks immediately and then at the start of every local calendar day.
func (s *Service) Run(ctx context.Context) {
	s.checkAndLog(ctx, time.Now())
	for {
		now := time.Now()
		nextDay := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
		timer := time.NewTimer(time.Until(nextDay))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case now = <-timer.C:
			s.checkAndLog(ctx, now)
		}
	}
}

func (s *Service) checkAndLog(ctx context.Context, now time.Time) {
	if err := s.Check(ctx, now); err != nil {
		s.logger.Error("monthly invoice check failed", "err", err)
	}
}

// Check creates every missing invoice for completed months in the current
// year. In January it checks December of the previous year instead.
func (s *Service) Check(ctx context.Context, now time.Time) error {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()

	names := make([]string, 0, len(s.chargers))
	for name := range s.chargers {
		names = append(names, name)
	}
	sort.Strings(names)
	var errs []error
	for _, period := range periodsToCheck(now) {
		to := monthEnd(period)
		for _, name := range names {
			source, ok := s.chargers[name].(charger.InvoiceSource)
			if !ok {
				continue
			}
			path, err := s.store.path(period.Year(), int(period.Month()), name)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if _, err := os.Stat(path); err == nil {
				continue
			} else if !os.IsNotExist(err) {
				errs = append(errs, fmt.Errorf("invoices: stat %s: %w", path, err))
				continue
			}
			pdf, err := source.Invoice(ctx, period, to)
			if err != nil {
				errs = append(errs, fmt.Errorf("invoices: collect charger %q for %s: %w", name, period.Format("2006-01"), err))
				continue
			}
			if err := writeAtomic(path, pdf); err != nil {
				errs = append(errs, err)
				continue
			}
			s.logger.Info("monthly invoice created", "charger", name, "period", period.Format("2006-01"), "path", path)
		}
	}
	return errors.Join(errs...)
}

func monthEnd(period time.Time) time.Time {
	return period.AddDate(0, 1, -1)
}

func periodsToCheck(now time.Time) []time.Time {
	currentMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	if now.Month() == time.January {
		return []time.Time{currentMonth.AddDate(0, -1, 0)}
	}
	periods := make([]time.Time, 0, int(now.Month())-1)
	for period := time.Date(now.Year(), time.January, 1, 0, 0, 0, 0, now.Location()); period.Before(currentMonth); period = period.AddDate(0, 1, 0) {
		periods = append(periods, period)
	}
	return periods
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("invoices: create %s: %w", dir, err)
	}
	temp, err := os.CreateTemp(dir, ".invoice-*.tmp")
	if err != nil {
		return fmt.Errorf("invoices: create temporary file: %w", err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o644); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return fmt.Errorf("invoices: write temporary file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("invoices: close temporary file: %w", err)
	}
	if err := os.Rename(tempName, path); err != nil {
		return fmt.Errorf("invoices: publish %s: %w", path, err)
	}
	return nil
}
