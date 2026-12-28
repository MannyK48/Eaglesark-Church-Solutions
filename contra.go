// Contra entries: the bank side of a cash entry.
//
// A contra is a posted cash-journal voucher (type 6) whose inv_mvoucher holds the number of the
// cash voucher it mirrors. Cash received is paid into the bank (Dr bank, Cr cash); cash paid
// out is drawn from the bank (Dr cash, Cr bank).
package main

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"time"
)

const vtContra = 6

func cashKind(tb map[string][]Row, acc string) (isCash, isPetty bool) {
	i := find(tb["tbl_accounts"], "id_accounts", acc)
	if i < 0 {
		return false, false
	}
	a := tb["tbl_accounts"][i]
	group := 0.0
	if j := find(tb["tbl_cftype"], "id_cftype", str(a["cftype_accounts"])); j >= 0 {
		group = num(tb["tbl_cftype"][j]["cfgroup_cftype"])
	}
	isCash = num(a["type_accounts"]) == 200 || group == 900
	return isCash, isCash && num(a["cftype_accounts"]) == 9001
}

type cashMove struct {
	acc            string
	currency, rate float64
	net            float64 // positive = received, negative = paid out
}

// cashMoves lists what a voucher did to cash in hand. It is empty for vouchers that need no
// contra: drafts, cancelled and opening/closing vouchers, contras themselves, and vouchers that
// already have a bank line.
func cashMoves(tb map[string][]Row, v Row) []cashMove {
	if num(v["confirm_mvoucher"]) != 1 || num(v["cancell_mvoucher"]) == 1 || num(v["vtype_mvoucher"]) == 5 || isContra(v) {
		return nil
	}
	sums := map[cashMove]float64{}
	for _, l := range tb["tbl_svoucher"] {
		if str(l["mv_svoucher"]) != str(v["id_mvoucher"]) {
			continue
		}
		acc := str(l["acc_svoucher"])
		isCash, isPetty := cashKind(tb, acc)
		if isCash && !isPetty {
			return nil
		}
		if isPetty {
			sums[cashMove{acc: acc, currency: num(l["currency_svoucher"]), rate: num(l["forex_svoucher"])}] += num(l["damt_svoucher"]) - num(l["camt_svoucher"])
		}
	}
	var out []cashMove
	for m, n := range sums {
		if n = math.Round(n*100) / 100; n != 0 {
			m.net = n
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].acc < out[j].acc })
	return out
}

func isContra(v Row) bool {
	return num(v["vtype_mvoucher"]) == vtContra && str(v["inv_mvoucher"]) != ""
}

// contraOf returns the position of the live contra for a voucher, or -1.
func contraOf(tb map[string][]Row, id string) int {
	for i, v := range tb["tbl_mvoucher"] {
		if isContra(v) && str(v["inv_mvoucher"]) == id && num(v["cancell_mvoucher"]) != 1 {
			return i
		}
	}
	return -1
}

func contraLines(moves []cashMove, bank, ref string) []Row {
	var out []Row
	for _, m := range moves {
		line := func(acc string, dr, cr float64) Row {
			return Row{"acc_svoucher": acc, "damt_svoucher": dr, "camt_svoucher": cr, "currency_svoucher": m.currency, "forex_svoucher": m.rate, "ref_svoucher": ref, "br_svoucher": 0.0}
		}
		a := math.Abs(m.net)
		if m.net > 0 {
			out = append(out, line(bank, a, 0), line(m.acc, 0, a))
		} else {
			out = append(out, line(m.acc, a, 0), line(bank, 0, a))
		}
	}
	return out
}

func checkBank(tb map[string][]Row, bank string) error {
	if isCash, isPetty := cashKind(tb, bank); !isCash || isPetty {
		return errors.New("Choose a bank account.")
	}
	return nil
}

// addContra creates the contra for voucher id, dated date (or the cash voucher's date).
func addContra(tb map[string][]Row, id, bank, date, ref string, emp float64) error {
	i := find(tb["tbl_mvoucher"], "id_mvoucher", id)
	if i < 0 {
		return fmt.Errorf("Voucher %s no longer exists.", id)
	}
	if err := checkBank(tb, bank); err != nil {
		return err
	}
	src := tb["tbl_mvoucher"][i]
	moves := cashMoves(tb, src)
	if len(moves) == 0 {
		return fmt.Errorf("%s has no cash entry that needs a bank side.", id)
	}
	if contraOf(tb, id) >= 0 {
		return fmt.Errorf("%s already has a contra entry.", id)
	}
	fyear := src["fyear_mvoucher"]
	if date == "" {
		date = str(src["date_mvoucher"])
	} else {
		fyear = date[:4]
	}
	if len(date) < 10 {
		return fmt.Errorf("%s has no date.", id)
	}
	date = date[:10]
	used := append([]Row{}, tb["tbl_mvoucher"]...)
	for _, l := range tb["tbl_svoucher"] {
		used = append(used, Row{"id_mvoucher": l["mv_svoucher"]})
	}
	cid, err := newID(used, "id_mvoucher", voucherPrefix[vtContra]+date[2:4]+date[5:7]+date[8:10], 4)
	if err != nil {
		return err
	}
	net := 0.0
	for _, m := range moves {
		net += m.net
	}
	text := "Contra: cash banked for " + id
	if net < 0 {
		text = "Contra: cash drawn from bank for " + id
	}
	h, err := clean("tbl_mvoucher", Row{"date_mvoucher": date, "fyear_mvoucher": fyear, "data_mvoucher": text, "confirm_mvoucher": 1.0,
		"inv_mvoucher": id, "vtype_mvoucher": float64(vtContra), "lamo_mvoucher": time.Now().Format("2006-01-02 15:04:05"),
		"co_mvoucher": src["co_mvoucher"], "br_mvoucher": src["br_mvoucher"], "cont_mvoucher": src["cont_mvoucher"], "emp_mvoucher": emp, "cancell_mvoucher": 0.0})
	if err != nil {
		return err
	}
	h["id_mvoucher"] = cid
	tb["tbl_mvoucher"] = append(tb["tbl_mvoucher"], h)
	return lines(tb, "tbl_svoucher", "mv_svoucher", cid, contraLines(moves, bank, ref))
}

// syncContra keeps an existing contra in step after its cash voucher was amended, cancelled or deleted.
func syncContra(tb map[string][]Row, id string) error {
	i := contraOf(tb, id)
	if i < 0 {
		return nil
	}
	c := copyRow(tb["tbl_mvoucher"][i])
	cid := str(c["id_mvoucher"])
	if j := find(tb["tbl_mvoucher"], "id_mvoucher", id); j >= 0 {
		c["br_mvoucher"] = tb["tbl_mvoucher"][j]["br_mvoucher"]
		tb["tbl_mvoucher"][i] = c
	}
	var moves []cashMove
	if j := find(tb["tbl_mvoucher"], "id_mvoucher", id); j >= 0 {
		moves = cashMoves(tb, tb["tbl_mvoucher"][j])
	}
	if len(moves) == 0 {
		c["cancell_mvoucher"] = 1.0
		tb["tbl_mvoucher"][i] = c
		return nil
	}
	var old []Row
	bank, ref := "", ""
	for _, l := range tb["tbl_svoucher"] {
		if str(l["mv_svoucher"]) != cid {
			continue
		}
		old = append(old, l)
		if isCash, isPetty := cashKind(tb, str(l["acc_svoucher"])); isCash && !isPetty {
			bank, ref = str(l["acc_svoucher"]), str(l["ref_svoucher"])
		}
	}
	if bank == "" {
		return nil // edited by hand into something else; leave it alone
	}
	next := contraLines(moves, bank, ref)
	// Re-use the old line numbers where the line is unchanged so bank-reconciliation ticks survive.
	taken := map[int]bool{}
	for _, l := range next {
		for k, o := range old {
			if !taken[k] && str(o["acc_svoucher"]) == str(l["acc_svoucher"]) && num(o["damt_svoucher"]) == num(l["damt_svoucher"]) && num(o["camt_svoucher"]) == num(l["camt_svoucher"]) {
				l["id_svoucher"], l["br_svoucher"], taken[k] = o["id_svoucher"], o["br_svoucher"], true
				break
			}
		}
	}
	return lines(tb, "tbl_svoucher", "mv_svoucher", cid, next)
}

// contra creates the bank side for a chosen list of cash vouchers, all or nothing.
func (s *server) contra(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		Sources []string `json:"sources"`
		Bank    string   `json:"bank"`
		Date    string   `json:"date"`
		Ref     string   `json:"ref"`
	}
	if !body(w, r, &in) {
		return
	}
	if u.Role == roleMAN {
		fail(w, 403, "Your role can view records but not change them.")
		return
	}
	if in.Date != "" {
		if _, err := time.Parse("2006-01-02", in.Date); err != nil {
			fail(w, 400, "Enter a valid banking date.")
			return
		}
	}
	err := s.st.mutate(func(tb map[string][]Row) error {
		for _, id := range in.Sources {
			if i := find(tb["tbl_mvoucher"], "id_mvoucher", id); i >= 0 && !u.may(tb["tbl_mvoucher"][i]["br_mvoucher"]) {
				return fmt.Errorf("Voucher %s no longer exists.", id)
			}
			if err := addContra(tb, id, in.Bank, in.Date, in.Ref, u.ID); err != nil {
				return err
			}
		}
		return nil
	})
	done(w, err, map[string]int{"created": len(in.Sources)})
}
