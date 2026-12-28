// First-run setup: an empty set of books, then the company, its branches and the administrator.
package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// blankData holds only the structure the program needs. It has no company, users or entries.
func blankData() Data {
	t := map[string][]Row{}
	for name := range schema {
		t[name] = []Row{}
	}
	named := func(table string, names ...string) {
		for i, n := range names {
			t[table] = append(t[table], Row{"id_" + table[4:]: float64(i + 1), "name_" + table[4:]: n})
		}
	}
	named("tbl_vtype", "Payment", "Journal", "Sales invoice", "Receipt", "Opening / closing", "Contra / cash journal", "Purchase", "Sales return", "Purchase return", "Stock journal")
	named("tbl_invtype", "Sales contract", "Purchase order")
	named("tbl_exnotype", "Debit note", "Credit note")
	named("tbl_contactype", "Supplier", "Visitor / donor", "Other")
	named("tbl_class", "General")
	for _, a := range []struct {
		id        float64
		name, cat string
	}{{10, "Income", "PL"}, {20, "Ministry expenditure", "PL"}, {30, "Administrative expenditure", "PL"}, {100, "Fixed assets", "BS"}, {200, "Cash and bank", "BS"},
		{300, "Other assets", "BS"}, {400, "Receivables", "BS"}, {800, "Payables", "BS"}, {900, "Capital and reserves", "BS"}} {
		t["tbl_acctype"] = append(t["tbl_acctype"], Row{"id_acctype": a.id, "name_acctype": a.name, "cat_acctype": a.cat})
	}
	for _, g := range []struct {
		id   float64
		name string
	}{{10, "Tithes, offerings and gifts"}, {20, "Payments"}, {50, "Other balances"}, {90, "Investing and financing"}, {900, "Cash and bank"}} {
		t["tbl_cfgroup"] = append(t["tbl_cfgroup"], Row{"id_cfgroup": g.id, "name_cfgroup": g.name})
	}
	for _, c := range []struct {
		id    float64
		name  string
		group float64
	}{{1001, "Tithes and offerings", 10}, {1002, "Gifts and other income", 10}, {2001, "Ministry payments", 20}, {2002, "Allowances, salaries and running costs", 20},
		{5001, "Receivables, payables and transfers", 50}, {9001, "Cash in hand", 900}, {9002, "Bank", 900}, {9101, "Equipment", 90}, {9103, "Capital and loans", 90}} {
		t["tbl_cftype"] = append(t["tbl_cftype"], Row{"id_cftype": c.id, "name_cftype": c.name, "cfgroup_cftype": c.group})
	}
	for _, u := range [][2]string{{"PCS", "Pieces"}, {"BOX", "Box"}, {"KG", "Kilogram"}} {
		t["tbl_gunit"] = append(t["tbl_gunit"], Row{"id_gunit": u[0], "name_gunit": u[1]})
	}
	for i, f := range []string{"General Fund", "Building Fund", "Welfare Fund", "Missions Fund"} {
		restricted := 1.0
		if i == 0 {
			restricted = 0
		}
		t["tbl_fund"] = append(t["tbl_fund"], Row{"id_fund": float64(i + 1), "name_fund": f, "restrict_fund": restricted})
	}
	return Data{Meta: map[string]any{"edition": "church", "unit": "Assembly", "created": time.Now().Format("2006-01-02")}, Tables: t}
}

// The church chart of accounts. fund is the fund an entry goes to unless another is chosen.
var starterAccounts = []struct {
	id, name     string
	kind, cftype float64
	fund         float64
}{
	{"CA100", "Cash in hand", 200, 9001, 0}, {"CA200", "Petty cash", 200, 9001, 0}, {"BK100", "Bank current account", 200, 9002, 0},
	{"AR100", "Advances and receivables", 400, 5001, 0}, {"IB100", "Inter-assembly transfers", 300, 5001, 0},
	{"FA100", "Equipment and instruments", 100, 9101, 0}, {"FA200", "Land and buildings", 100, 9101, 0},
	{"AP100", "Payables", 800, 5001, 0}, {"LN100", "Loans", 800, 9103, 0}, {"AF100", "Accumulated fund", 900, 9103, 0},
	{"IN100", "Tithes", 10, 1001, 1}, {"IN110", "Sunday offering", 10, 1001, 1}, {"IN120", "Midweek offering", 10, 1001, 1},
	{"IN130", "Thanksgiving offering", 10, 1001, 1}, {"IN140", "Harvest proceeds", 10, 1001, 1},
	{"IN200", "Building fund contributions", 10, 1002, 2}, {"IN210", "Welfare contributions", 10, 1002, 3}, {"IN220", "Missions offering", 10, 1002, 4},
	{"IN300", "Donations", 10, 1002, 1}, {"IN900", "Other income", 10, 1002, 1},
	{"EX100", "Welfare payments", 20, 2001, 3}, {"EX110", "Missions and evangelism", 20, 2001, 4}, {"EX120", "Programmes and conventions", 20, 2001, 1},
	{"EX130", "Building project costs", 20, 2001, 2},
	{"EX200", "Ministers' allowances", 30, 2002, 1}, {"EX210", "Staff salaries", 30, 2002, 1}, {"EX220", "Rent", 30, 2002, 1},
	{"EX230", "Utilities", 30, 2002, 1}, {"EX240", "Transport", 30, 2002, 1}, {"EX250", "Repairs and maintenance", 30, 2002, 1},
	{"EX260", "Stationery and printing", 30, 2002, 1}, {"EX290", "General expenses", 30, 2002, 1},
}

func (s *server) setup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Company  Row    `json:"company"`
		Currency string `json:"currency"`
		Branches []Row  `json:"branches"` // the first is the head office
		Admin    string `json:"admin"`
		Password string `json:"password"`
		Chart    bool   `json:"chart"`
		Unit     string `json:"unit"`
	}
	if !body(w, r, &in) {
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	unit := "Assembly"
	if in.Unit == "Branch" || in.Unit == "Parish" {
		unit = in.Unit
	}
	err := s.st.mutate(func(tb map[string][]Row) error {
		if len(tb["tbl_employee"]) > 0 {
			return errors.New("This program has already been set up. Please sign in.")
		}
		s.st.data.Meta["unit"] = unit
		co, err := clean("tbl_company", in.Company)
		if err != nil {
			return err
		}
		if co["name_company"] == nil {
			return errors.New("Enter the church name.")
		}
		if m := num(co["fmonth_company"]); m < 1 || m > 12 || m != float64(int(m)) {
			return errors.New("Choose the month the financial year ends in.")
		}
		cur, admin := strings.TrimSpace(in.Currency), strings.TrimSpace(in.Admin)
		if cur == "" {
			return errors.New("Enter the main currency.")
		}
		if admin == "" {
			return errors.New("Enter the administrator's name.")
		}
		if len(in.Password) < 6 {
			return errors.New("Use a password of at least 6 characters.")
		}
		co["id_company"] = 1.0
		tb["tbl_company"] = []Row{co}
		tb["tbl_currency"] = []Row{{"id_currency": 1.0, "name_currency": cur}}

		seen := map[string]bool{}
		var branches, stores []Row
		for _, b := range in.Branches {
			row, err := clean("tbl_branch", b)
			if err != nil {
				return err
			}
			name := str(row["name_branch"])
			if name == "" {
				continue
			}
			if seen[strings.ToLower(name)] {
				return fmt.Errorf("The branch %s is listed twice.", name)
			}
			seen[strings.ToLower(name)] = true
			n := len(branches) + 1
			row["id_branch"] = float64(n)
			branches = append(branches, row)
			stores = append(stores, Row{"id_glocate": fmt.Sprintf("L%02d", n), "name_glocate": name + " store"})
		}
		if len(branches) == 0 {
			return errors.New("Enter at least the headquarters.")
		}
		tb["tbl_branch"], tb["tbl_glocate"] = branches, stores

		if in.Chart {
			var acc []Row
			for _, a := range starterAccounts {
				acc = append(acc, Row{"id_accounts": a.id, "name_accounts": a.name, "type_accounts": a.kind, "cftype_accounts": a.cftype})
				if a.fund > 0 {
					acc[len(acc)-1]["fund_accounts"] = a.fund
				}
			}
			sortRows(acc, "id_accounts")
			tb["tbl_accounts"] = acc
		}
		tb["tbl_employee"] = []Row{{"id_employee": 1.0, "name_employee": admin, "gp_employee": float64(roleFC), "br_employee": 0.0, "pw_hash": hashPassword(in.Password)}}
		return nil
	})
	done(w, err, true)
}
