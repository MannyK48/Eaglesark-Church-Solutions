// Funds: money given for a purpose. A fund's balance is its income less its spending,
// plus whatever was brought forward or moved to it through the accumulated fund.
package main

import (
	"errors"
	"fmt"
)

const generalFund = 1.0

func fundOf(line Row) float64 {
	if f := num(line["fund_svoucher"]); f > 0 {
		return f
	}
	return generalFund
}

// fundBalances totals each fund over posted vouchers, for the whole church.
func fundBalances(tb map[string][]Row) map[float64]float64 {
	counts := map[string]bool{} // accounts whose movements change a fund
	kind := map[string]string{}
	for _, t := range tb["tbl_acctype"] {
		kind[str(t["id_acctype"])] = str(t["cat_acctype"])
	}
	for _, a := range tb["tbl_accounts"] {
		t := str(a["type_accounts"])
		counts[str(a["id_accounts"])] = kind[t] == "PL" || t == "900"
	}
	posted := map[string]bool{}
	for _, v := range tb["tbl_mvoucher"] {
		posted[str(v["id_mvoucher"])] = num(v["confirm_mvoucher"]) == 1 && num(v["cancell_mvoucher"]) != 1
	}
	out := map[float64]float64{}
	for _, l := range tb["tbl_svoucher"] {
		if posted[str(l["mv_svoucher"])] && counts[str(l["acc_svoucher"])] {
			out[fundOf(l)] += (num(l["camt_svoucher"]) - num(l["damt_svoucher"])) * num(l["forex_svoucher"])
		}
	}
	return out
}

// guardFunds refuses a change that takes a restricted fund further below zero.
func guardFunds(before map[float64]float64, tb map[string][]Row) error {
	after := fundBalances(tb)
	for _, f := range tb["tbl_fund"] {
		id := num(f["id_fund"])
		if num(f["restrict_fund"]) == 1 && after[id] < -0.005 && after[id] < before[id]-0.005 {
			return fmt.Errorf("The %s is restricted and holds %.2f. This entry would overspend it by %.2f.", str(f["name_fund"]), max(before[id], 0), -after[id])
		}
	}
	return nil
}

// checkGiving fills in each line's fund and checks the member it names.
func checkGiving(tb map[string][]Row, u user, voucher string, lines []Row) error {
	already := map[string]bool{}
	for _, l := range tb["tbl_svoucher"] {
		if voucher != "" && str(l["mv_svoucher"]) == voucher {
			already[str(l["member_svoucher"])] = true
		}
	}
	for n, l := range lines {
		if num(l["fund_svoucher"]) == 0 {
			l["fund_svoucher"] = generalFund
			if i := find(tb["tbl_accounts"], "id_accounts", str(l["acc_svoucher"])); i >= 0 && num(tb["tbl_accounts"][i]["fund_accounts"]) > 0 {
				l["fund_svoucher"] = tb["tbl_accounts"][i]["fund_accounts"]
			}
		}
		if !exists(tb, "tbl_fund", l["fund_svoucher"]) {
			return fmt.Errorf("Line %d: choose a fund.", n+1)
		}
		if str(l["member_svoucher"]) == "" || num(l["member_svoucher"]) == 0 {
			l["member_svoucher"] = nil
			continue
		}
		i := find(tb["tbl_member"], "id_member", str(l["member_svoucher"]))
		if i < 0 {
			return errors.New("That member no longer exists.")
		}
		if !u.may(tb["tbl_member"][i]["br_member"]) && !already[str(l["member_svoucher"])] {
			return errors.New("That member belongs elsewhere.")
		}
	}
	return nil
}
