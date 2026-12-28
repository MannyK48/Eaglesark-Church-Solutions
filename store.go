package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Row = map[string]any

type Data struct {
	Meta   map[string]any   `json:"meta"`
	Tables map[string][]Row `json:"tables"`
}

// table describes one table: key column, whether the key is auto-numbered,
// and the columns in other tables that point at it.
type table struct {
	pk   string
	auto bool
	cols string
	refs []string
}

var schema = map[string]table{
	"tbl_branch":     {"id_branch", true, "name_branch:s add_branch:s tel_branch:s", []string{"tbl_mvoucher.br_mvoucher", "tbl_minv.br_minv", "tbl_exnote.br_exnote", "tbl_employee.br_employee", "tbl_member.br_member"}},
	"tbl_fund":       {"id_fund", true, "name_fund:s restrict_fund:n", []string{"tbl_svoucher.fund_svoucher", "tbl_accounts.fund_accounts"}},
	"tbl_member":     {"id_member", true, "no_member:s name_member:s br_member:n tel_member:s add_member:s status_member:n", []string{"tbl_svoucher.member_svoucher"}},
	"tbl_accounts":   {"id_accounts", false, "name_accounts:s type_accounts:n cftype_accounts:n fund_accounts:n", []string{"tbl_svoucher.acc_svoucher", "tbl_items.acc_items", "tbl_products.acc_products"}},
	"tbl_acctype":    {"id_acctype", true, "name_acctype:s cat_acctype:s", []string{"tbl_accounts.type_accounts"}},
	"tbl_cfgroup":    {"id_cfgroup", true, "name_cfgroup:s", []string{"tbl_cftype.cfgroup_cftype"}},
	"tbl_cftype":     {"id_cftype", true, "name_cftype:s cfgroup_cftype:n", []string{"tbl_accounts.cftype_accounts"}},
	"tbl_class":      {"id_class", true, "name_class:s", []string{"tbl_items.class_items", "tbl_stvoucher.class_stvoucher"}},
	"tbl_items":      {"id_items", true, "name_items:s class_items:n rprice_items:n runit_items:s acc_items:s", []string{"tbl_stvoucher.item_stvoucher"}},
	"tbl_products":   {"id_products", false, "title_products:s name_products:s qtymt_products:n acc_products:s rpri_products:n gunit_products:s", []string{"tbl_sivoucher.pro_sivoucher", "tbl_sinv.prod_sinv"}},
	"tbl_contacts":   {"id_contacts", true, "name_contacts:s type_contacts:n add_contacts:s tel_contacts:s term_contacts:n", []string{"tbl_mvoucher.cont_mvoucher", "tbl_minv.cont_minv", "tbl_exnote.contacts_exnote"}},
	"tbl_contactype": {"id_contactype", true, "name_contactype:s", []string{"tbl_contacts.type_contacts"}},
	"tbl_payee":      {"id_payee", true, "name_payee:s tel1_payee:s tel2_payee:s cont_payee:n", []string{"tbl_mvoucher.payee_mvoucher"}},
	"tbl_company":    {"id_company", true, "name_company:s site_company:s add_company:s rc_company:s vat_company:s tel_company:s fax_company:s fmonth_company:n email_company:s url_company:s", []string{"tbl_mvoucher.co_mvoucher"}},
	"tbl_currency":   {"id_currency", true, "name_currency:s", []string{"tbl_svoucher.currency_svoucher", "tbl_sivoucher.currency_sivoucher", "tbl_sinv.currency_sinv"}},
	"tbl_gforex":     {"id_gforex", true, "currency_gforex:n date_gforex:d rate_gforex:n", nil},
	"tbl_gunit":      {"id_gunit", false, "name_gunit:s", []string{"tbl_products.gunit_products"}},
	"tbl_glocate":    {"id_glocate", false, "name_glocate:s", []string{"tbl_sivoucher.glocate_sivoucher"}},
	"tbl_vtype":      {"id_vtype", true, "name_vtype:s", nil},
	"tbl_invtype":    {"id_invtype", true, "name_invtype:s", nil},
	"tbl_exnotype":   {"id_exnotype", true, "name_exnotype:s", nil},
	"tbl_exnote":     {"id_exnote", true, "date_exnote:d type_exnote:n contacts_exnote:n description_exnote:s amt_exnote:n lamo_exnote:d co_exnote:n mv_exnote:s emp_exnote:n pint_exnote:n br_exnote:n", nil},
	"tbl_employee":   {"id_employee", true, "name_employee:s gp_employee:n br_employee:n", []string{"tbl_mvoucher.emp_mvoucher", "tbl_minv.emp_minv"}},
	"tbl_mvoucher":   {"id_mvoucher", false, "date_mvoucher:d fyear_mvoucher:s data_mvoucher:s confirm_mvoucher:n exnote_mvoucher:n inv_mvoucher:s vtype_mvoucher:n lamo_mvoucher:d co_mvoucher:n cont_mvoucher:n payee_mvoucher:n emp_mvoucher:n payee2_mvoucher:s cancell_mvoucher:n br_mvoucher:n", nil},
	"tbl_svoucher":   {"id_svoucher", true, "mv_svoucher:s acc_svoucher:s damt_svoucher:n camt_svoucher:n lamo_svoucher:d chq_svoucher:s ref_svoucher:s forex_svoucher:n currency_svoucher:n tdate_svoucher:d br_svoucher:n fund_svoucher:n member_svoucher:n", nil},
	"tbl_sivoucher":  {"id_sivoucher", true, "mv_sivoucher:s qty_sivoucher:n pcs_sivoucher:n price_sivoucher:n lamo_sivoucher:d pro_sivoucher:s currency_sivoucher:n forex_sivoucher:n glocate_sivoucher:s", nil},
	"tbl_stvoucher":  {"id_stvoucher", true, "mv_stvoucher:s class_stvoucher:n item_stvoucher:n pri_stvoucher:n lamo_stvoucher:d note_stvoucher:s qty_stvoucher:n curreny_stvouher:n forex_stvoucher:n", nil},
	"tbl_minv":       {"id_minv", false, "co_minv:n cont_minv:n date_minv:d mv_minv:s driver_minv:s lamo_minv:d emp_minv:n confirm_minv:n cancell_minv:n ddate_minv:d type_minv:n cp_minv:n br_minv:n", nil},
	"tbl_sinv":       {"id_sinv", true, "minv_sinv:s prod_sinv:s qty_sinv:n unit_sinv:s tqty_sinv:n tunit_sinv:s priv_sinv:n prinv_sinv:n vat_sinv:n pc_sinv:n lamo_sinv:d currency_sinv:n", nil},
	"tbl_fifo":       {"ffid", true, "ffdate:d ffpid:s ffbqty:n ffcost:n ffpqty:n ffrno:n", nil},
}

type Store struct {
	mu   sync.Mutex
	dir  string
	data Data
}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case bool:
		if x {
			return 1
		}
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
	}
	return 0
}

// clean keeps only known columns and converts them to the right type.
func clean(name string, in Row) (Row, error) {
	t := schema[name]
	out := Row{}
	for _, f := range strings.Fields(t.cols) {
		col, kind, _ := strings.Cut(f, ":")
		v, ok := in[col]
		if !ok || v == nil || str(v) == "" {
			out[col] = nil
			continue
		}
		switch kind {
		case "n":
			if s, isS := v.(string); isS {
				if _, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err != nil {
					return nil, fmt.Errorf("%q is not a number", s)
				}
			}
			out[col] = num(v)
		case "d":
			s := str(v)
			if len(s) < 10 {
				return nil, fmt.Errorf("%q is not a date", s)
			}
			if _, err := time.Parse("2006-01-02", s[:10]); err != nil {
				return nil, fmt.Errorf("%q is not a date", s)
			}
			out[col] = s
		default:
			out[col] = strings.TrimSpace(str(v))
		}
	}
	return out, nil
}

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	k, _ := pbkdf2.Key(sha256.New, pw, salt, 200000, 32)
	return base64.StdEncoding.EncodeToString(salt) + "$" + base64.StdEncoding.EncodeToString(k)
}

func checkPassword(pw, stored string) bool {
	a, b, ok := strings.Cut(stored, "$")
	if !ok {
		return false
	}
	salt, e1 := base64.StdEncoding.DecodeString(a)
	want, e2 := base64.StdEncoding.DecodeString(b)
	if e1 != nil || e2 != nil {
		return false
	}
	k, _ := pbkdf2.Key(sha256.New, pw, salt, 200000, 32)
	return subtle.ConstantTimeCompare(k, want) == 1
}

func sortRows(rows []Row, pk string) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i][pk], rows[j][pk]
		if x, ok := a.(float64); ok {
			return x < num(b)
		}
		return str(a) < str(b)
	})
}

func (s *Store) path() string { return filepath.Join(s.dir, "eaglsark-data.json") }

func openStore(dir string) (*Store, error) {
	s := &Store{dir: dir}
	if err := os.MkdirAll(filepath.Join(dir, "backups"), 0o700); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		s.data = blankData()
		return s, s.save()
	} else if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.data); err != nil {
		return nil, fmt.Errorf("the data file %s is damaged (%v). Restore a copy from the backups folder", s.path(), err)
	}
	if str(s.data.Meta["edition"]) != "church" {
		return nil, fmt.Errorf("the data file %s belongs to a different edition of this program", s.path())
	}
	s.backup("start")
	return s, nil
}

// backup copies the current data file into backups/, keeping the newest 60.
func (s *Store) backup(tag string) error {
	b, err := os.ReadFile(s.path())
	if err != nil {
		return err
	}
	dir := filepath.Join(s.dir, "backups")
	stamp := time.Now().Format("20060102-150405")
	if tag == "start" || tag == "daily" {
		stamp, tag = time.Now().Format("20060102")+"-000000", "daily"
		if _, err := os.Stat(filepath.Join(dir, stamp+"-daily.json")); err == nil {
			return nil
		}
	}
	if err := os.WriteFile(filepath.Join(dir, stamp+"-"+tag+".json"), b, 0o600); err != nil {
		return err
	}
	list, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	sort.Strings(list)
	for len(list) > 60 {
		os.Remove(list[0])
		list = list[1:]
	}
	return nil
}

func (s *Store) save() error {
	b, err := json.Marshal(s.data)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(s.dir, "save-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), s.path())
}

// mutate applies fn to a copy of the tables and only keeps it if fn and the save both succeed.
func (s *Store) mutate(fn func(t map[string][]Row) error) error {
	old := s.data.Tables
	cp := make(map[string][]Row, len(old))
	for k, v := range old {
		cp[k] = append([]Row{}, v...)
	}
	if err := fn(cp); err != nil {
		return err
	}
	s.backup("daily")
	s.data.Tables = cp
	if err := s.save(); err != nil {
		s.data.Tables = old
		return fmt.Errorf("could not save: %w", err)
	}
	return nil
}

func find(rows []Row, col, val string) int {
	for i, r := range rows {
		if str(r[col]) == val {
			return i
		}
	}
	return -1
}

func nextNum(rows []Row, col string) float64 {
	m := 0.0
	for _, r := range rows {
		m = math.Max(m, num(r[col]))
	}
	return m + 1
}
