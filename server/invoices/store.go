package invoices

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Invoice describes one PDF persisted in the invoice folder.
type Invoice struct {
	Year     int    `json:"year"`
	Month    int    `json:"month"`
	Charger  string `json:"charger"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
}

// Store lists and opens invoices beneath a configured root directory.
type Store struct {
	root string
}

func NewStore(root string) *Store { return &Store{root: root} }

func (s *Store) List() ([]Invoice, error) {
	invoices := []Invoice{}
	err := filepath.WalkDir(s.root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		relative, err := filepath.Rel(s.root, path)
		if err != nil {
			return err
		}
		parts := strings.Split(filepath.ToSlash(relative), "/")
		if len(parts) != 4 {
			return nil
		}
		year, yearErr := strconv.Atoi(parts[0])
		month, monthErr := strconv.Atoi(parts[1])
		if yearErr != nil || monthErr != nil || month < 1 || month > 12 ||
			parts[3] != fmt.Sprintf("invoice-%02d.pdf", month) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		invoices = append(invoices, Invoice{
			Year: year, Month: month, Charger: parts[2], Filename: parts[3], Size: info.Size(),
		})
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("invoices: list %s: %w", s.root, err)
	}
	sort.Slice(invoices, func(i, j int) bool {
		if invoices[i].Year != invoices[j].Year {
			return invoices[i].Year > invoices[j].Year
		}
		if invoices[i].Month != invoices[j].Month {
			return invoices[i].Month > invoices[j].Month
		}
		return invoices[i].Charger < invoices[j].Charger
	})
	return invoices, nil
}

func (s *Store) Open(year, month int, charger string) (*os.File, error) {
	path, err := s.path(year, month, charger)
	if err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		return nil, fmt.Errorf("invoices: resolve root: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("invoices: invoice path escapes root")
	}
	return os.Open(resolved)
}

func (s *Store) path(year, month int, charger string) (string, error) {
	if year < 2000 || year > 9999 || month < 1 || month > 12 || !safeName(charger) {
		return "", fmt.Errorf("invoices: invalid invoice path")
	}
	return filepath.Join(s.root, fmt.Sprintf("%04d", year), fmt.Sprintf("%02d", month), charger,
		fmt.Sprintf("invoice-%02d.pdf", month)), nil
}

func safeName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		!strings.ContainsAny(name, `/\\`)
}
