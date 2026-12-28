package main

import (
	"bufio"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFS embed.FS

type session struct {
	emp  string
	seen time.Time
}

type server struct {
	st       *Store
	mu       sync.Mutex
	sessions map[string]*session
	fails    int
	lockedTo time.Time
}

// appID tells a running copy of this edition apart from anything else on the port.
const appID = "eaglsark-church"

// Cookies are shared between ports, so the name must be this edition's own.
const cookie = "esc"

// Roles follow the group codes of the original database.
const (
	roleFC  = 0  // Financial Controller: everything
	roleSAC = 1  // Senior Accountant: may amend posted entries
	roleMAN = 6  // Management: view only
	roleDOR = 99 // Dormant: no access
)

func main() {
	var dirFlag = flag.String("data", "", "folder for the data file")
	var port = flag.Int("port", 8785, "local port")
	var noOpen = flag.Bool("no-browser", false, "do not open a browser window")
	var reset = flag.Bool("reset-password", false, "set a new password for a user")
	flag.Parse()

	dir := *dirFlag
	if dir == "" {
		dir = defaultDataDir()
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/", *port)
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		if alreadyRunning(url) {
			if !*noOpen {
				openWindow(url)
			}
			return
		}
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		must(err)
		url = "http://" + ln.Addr().String() + "/"
	}
	st, err := openStore(dir)
	must(err)
	if *reset {
		resetPassword(st)
		return
	}
	s := &server{st: st, sessions: map[string]*session{}}
	fmt.Println("Eaglsark Plus is running.")
	fmt.Println("  Open in your browser:", url)
	fmt.Println("  Your data is kept in:", dir)
	fmt.Println("Keep this window open while you work. Close it to stop the program.")
	if !*noOpen {
		go func() { time.Sleep(300 * time.Millisecond); openWindow(url) }()
	}
	srv := &http.Server{Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second}
	must(srv.Serve(ln))
}

func must(err error) {
	if err != nil {
		log.Print(err)
		if runtime.GOOS == "windows" {
			fmt.Println("Press Enter to close.")
			bufio.NewReader(os.Stdin).ReadString('\n')
		}
		os.Exit(1)
	}
}

func defaultDataDir() string {
	if exe, err := os.Executable(); err == nil && runtime.GOOS != "darwin" {
		d := filepath.Join(filepath.Dir(exe), "EaglsarkChurchData")
		if os.MkdirAll(d, 0o700) == nil {
			if f, err := os.CreateTemp(d, "probe-*"); err == nil {
				f.Close()
				os.Remove(f.Name())
				return d
			}
		}
	}
	base, err := os.UserConfigDir()
	must(err)
	return filepath.Join(base, "EaglsarkChurch")
}

func alreadyRunning(url string) bool {
	c := http.Client{Timeout: time.Second}
	r, err := c.Get(url + "api/ping")
	if err != nil {
		return false
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 100))
	return strings.Contains(string(b), appID)
}

// openWindow prefers an app-style window (no address bar) and falls back to the default browser.
func openWindow(url string) {
	switch runtime.GOOS {
	case "windows":
		for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")} {
			for _, rel := range []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`} {
				p := filepath.Join(base, rel)
				if _, err := os.Stat(p); base != "" && err == nil {
					if exec.Command(p, "--app="+url).Start() == nil {
						return
					}
				}
			}
		}
		exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		exec.Command("open", url).Start()
	default:
		exec.Command("xdg-open", url).Start()
	}
}

func resetPassword(st *Store) {
	in := bufio.NewReader(os.Stdin)
	for _, e := range st.data.Tables["tbl_employee"] {
		fmt.Printf("  %s: %s\n", str(e["id_employee"]), str(e["name_employee"]))
	}
	fmt.Print("User number: ")
	id, _ := in.ReadString('\n')
	fmt.Print("New password: ")
	pw, _ := in.ReadString('\n')
	pw = strings.TrimRight(pw, "\r\n")
	must(st.mutate(func(t map[string][]Row) error {
		i := find(t["tbl_employee"], "id_employee", strings.TrimSpace(id))
		if i < 0 || pw == "" {
			return errors.New("nothing changed: unknown user or empty password")
		}
		r := copyRow(t["tbl_employee"][i])
		r["pw_hash"] = hashPassword(pw)
		t["tbl_employee"][i] = r
		return nil
	}))
	fmt.Println("Password changed.")
}

func copyRow(r Row) Row {
	c := Row{}
	for k, v := range r {
		c[k] = v
	}
	return c
}

type user struct {
	ID   float64 `json:"id"`
	Name string  `json:"name"`
	Role int     `json:"role"`
	// Branch is the only branch this user may work in; 0 means every branch.
	Branch float64 `json:"branch"`
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServerFS(sub))
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		s.st.mu.Lock()
		defer s.st.mu.Unlock()
		reply(w, map[string]any{"app": appID, "setup": len(s.st.data.Tables["tbl_employee"]) == 0})
	})
	mux.HandleFunc("POST /api/setup", s.setup)
	mux.HandleFunc("GET /api/users", s.users)
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(cookie); err == nil {
			s.mu.Lock()
			delete(s.sessions, c.Value)
			s.mu.Unlock()
		}
		reply(w, true)
	})
	mux.HandleFunc("GET /api/data", s.auth(s.getData))
	mux.HandleFunc("POST /api/row", s.auth(s.saveRow))
	mux.HandleFunc("POST /api/delete", s.auth(s.deleteRow))
	mux.HandleFunc("POST /api/voucher", s.auth(s.saveVoucher))
	mux.HandleFunc("POST /api/invoice", s.auth(s.saveInvoice))
	mux.HandleFunc("POST /api/reconcile", s.auth(s.reconcile))
	mux.HandleFunc("POST /api/contra", s.auth(s.contra))
	mux.HandleFunc("POST /api/password", s.auth(s.password))
	mux.HandleFunc("GET /api/backup", s.auth(s.downloadBackup))
	mux.HandleFunc("POST /api/import", s.auth(s.importFile))

	// Only answer requests addressed to this computer, and only accept changes from our own page.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, _, err := net.SplitHostPort(r.Host)
		if err != nil || (h != "127.0.0.1" && h != "localhost") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method == "POST" && r.Header.Get("X-Eaglsark") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func body(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(v); err != nil {
		fail(w, 400, "could not read the request")
		return false
	}
	return true
}

// auth runs a handler with the store locked, for a signed-in user.
func (s *server) auth(h func(http.ResponseWriter, *http.Request, user)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookie)
		if err != nil {
			fail(w, 401, "Please sign in.")
			return
		}
		s.mu.Lock()
		se := s.sessions[c.Value]
		if se == nil || time.Since(se.seen) > 8*time.Hour {
			delete(s.sessions, c.Value)
			s.mu.Unlock()
			fail(w, 401, "Please sign in.")
			return
		}
		se.seen = time.Now()
		emp := se.emp
		s.mu.Unlock()
		s.st.mu.Lock()
		defer s.st.mu.Unlock()
		es := s.st.data.Tables["tbl_employee"]
		i := find(es, "id_employee", emp)
		if i < 0 || int(num(es[i]["gp_employee"])) == roleDOR {
			fail(w, 401, "This account no longer has access.")
			return
		}
		x := user{num(es[i]["id_employee"]), str(es[i]["name_employee"]), int(num(es[i]["gp_employee"])), num(es[i]["br_employee"])}
		if x.Role == roleFC {
			x.Branch = 0
		}
		h(w, r, x)
	}
}

func (s *server) users(w http.ResponseWriter, r *http.Request) {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	out := []user{}
	for _, e := range s.st.data.Tables["tbl_employee"] {
		if int(num(e["gp_employee"])) != roleDOR && str(e["pw_hash"]) != "" {
			out = append(out, user{ID: num(e["id_employee"]), Name: str(e["name_employee"])})
		}
	}
	reply(w, out)
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID       float64 `json:"id"`
		Password string  `json:"password"`
	}
	if !body(w, r, &in) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().Before(s.lockedTo) {
		fail(w, 429, "Too many wrong passwords. Wait a minute and try again.")
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	es := s.st.data.Tables["tbl_employee"]
	i := find(es, "id_employee", str(in.ID))
	if i < 0 || int(num(es[i]["gp_employee"])) == roleDOR || !checkPassword(in.Password, str(es[i]["pw_hash"])) {
		s.fails++
		if s.fails >= 5 {
			s.fails, s.lockedTo = 0, time.Now().Add(time.Minute)
		}
		fail(w, 401, "Wrong password.")
		return
	}
	s.fails = 0
	b := make([]byte, 24)
	rand.Read(b)
	tok := hex.EncodeToString(b)
	s.sessions[tok] = &session{str(in.ID), time.Now()}
	http.SetCookie(w, &http.Cookie{Name: cookie, Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	reply(w, true)
}

func (s *server) getData(w http.ResponseWriter, r *http.Request, u user) {
	out := map[string][]Row{}
	for k, v := range visible(s.st.data.Tables, u) {
		if k != "tbl_employee" {
			out[k] = v
			continue
		}
		out[k] = []Row{}
		for _, e := range v {
			out[k] = append(out[k], Row{"id_employee": e["id_employee"], "name_employee": e["name_employee"], "gp_employee": e["gp_employee"], "br_employee": e["br_employee"], "has_password": str(e["pw_hash"]) != ""})
		}
	}
	reply(w, map[string]any{"user": u, "meta": s.st.data.Meta, "tables": out, "folder": s.st.dir})
}

func done(w http.ResponseWriter, err error, v any) {
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	reply(w, v)
}

var adminTables = map[string]bool{"tbl_employee": true, "tbl_company": true, "tbl_vtype": true, "tbl_invtype": true, "tbl_exnotype": true, "tbl_branch": true, "tbl_fund": true}

var lineTables = map[string]bool{"tbl_mvoucher": true, "tbl_svoucher": true, "tbl_sivoucher": true, "tbl_stvoucher": true, "tbl_minv": true, "tbl_sinv": true, "tbl_fifo": true}

func allowed(u user, table string) error {
	if _, ok := schema[table]; !ok || lineTables[table] {
		return errors.New("unknown table")
	}
	if u.Role == roleMAN {
		return errors.New("Your role can view records but not change them.")
	}
	if adminTables[table] && u.Role != roleFC {
		return errors.New("Only the Financial Controller can change this.")
	}
	return nil
}

var localCol = map[string]string{"tbl_exnote": "br_exnote", "tbl_member": "br_member"}

func (s *server) saveRow(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		Table    string `json:"table"`
		Key      any    `json:"key"` // existing key, null for a new record
		Row      Row    `json:"row"`
		Password string `json:"password"`
	}
	if !body(w, r, &in) {
		return
	}
	if err := allowed(u, in.Table); err != nil {
		fail(w, 403, err.Error())
		return
	}
	t := schema[in.Table]
	row, err := clean(in.Table, in.Row)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	for col, v := range row {
		if strings.HasPrefix(col, "name_") && v == nil {
			fail(w, 400, "Please enter a name.")
			return
		}
	}
	err = s.st.mutate(func(tb map[string][]Row) error {
		rows := tb[in.Table]
		if col := localCol[in.Table]; col != "" {
			if i := find(rows, t.pk, str(in.Key)); in.Key != nil && i >= 0 && !u.may(rows[i][col]) {
				return errors.New("That record no longer exists.")
			}
			if err := setBranch(tb, u, row, col); err != nil {
				return err
			}
		}
		if in.Table == "tbl_employee" {
			if num(row["br_employee"]) == 0 || int(num(row["gp_employee"])) == roleFC {
				row["br_employee"] = 0.0
			} else if !exists(tb, "tbl_branch", row["br_employee"]) {
				return errors.New("Choose a branch.")
			}
		}
		if in.Key == nil {
			if t.auto {
				row[t.pk] = nextNum(rows, t.pk)
				// A contact number already quoted on old vouchers can be given its name back.
				if id := num(in.Row[t.pk]); in.Table == "tbl_contacts" && id > 0 {
					if find(rows, t.pk, str(id)) >= 0 {
						return errors.New("That contact number is already used.")
					}
					row[t.pk] = id
				} else if in.Table == "tbl_contacts" {
					for _, x := range append(append([]Row{}, tb["tbl_mvoucher"]...), tb["tbl_minv"]...) {
						row[t.pk] = max(num(row[t.pk]), num(x["cont_mvoucher"])+1, num(x["cont_minv"])+1)
					}
				}
			} else {
				id := strings.TrimSpace(str(in.Row[t.pk]))
				if id == "" {
					return errors.New("Please enter a code.")
				}
				if find(rows, t.pk, id) >= 0 {
					return fmt.Errorf("The code %s is already used.", id)
				}
				row[t.pk] = id
			}
			if in.Table == "tbl_employee" {
				if in.Password == "" {
					return errors.New("Set a password for the new user.")
				}
				row["pw_hash"] = hashPassword(in.Password)
			}
			tb[in.Table] = append(rows, row)
		} else {
			i := find(rows, t.pk, str(in.Key))
			if i < 0 {
				return errors.New("That record no longer exists.")
			}
			row[t.pk] = rows[i][t.pk]
			if in.Table == "tbl_employee" {
				row["pw_hash"] = rows[i]["pw_hash"]
				if in.Password != "" {
					row["pw_hash"] = hashPassword(in.Password)
				}
				if num(row[t.pk]) == u.ID && int(num(row["gp_employee"])) != roleFC {
					return errors.New("You cannot remove your own administrator role.")
				}
			}
			rows[i] = row
		}
		return nil
	})
	done(w, err, map[string]any{"key": row[t.pk]})
}

func (s *server) deleteRow(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		Table string `json:"table"`
		Key   any    `json:"key"`
	}
	if !body(w, r, &in) {
		return
	}
	// Draft vouchers and invoices may be deleted together with their lines.
	if in.Table == "tbl_mvoucher" || in.Table == "tbl_minv" {
		done(w, s.deleteDocument(u, in.Table, str(in.Key)), true)
		return
	}
	if err := allowed(u, in.Table); err != nil {
		fail(w, 403, err.Error())
		return
	}
	t := schema[in.Table]
	err := s.st.mutate(func(tb map[string][]Row) error {
		id := str(in.Key)
		i := find(tb[in.Table], t.pk, id)
		if i < 0 {
			return errors.New("That record no longer exists.")
		}
		if col := localCol[in.Table]; col != "" && !u.may(tb[in.Table][i][col]) {
			return errors.New("That record no longer exists.")
		}
		if in.Table == "tbl_fund" && num(in.Key) == generalFund {
			return errors.New("The General Fund cannot be deleted.")
		}
		if in.Table == "tbl_branch" && len(tb[in.Table]) == 1 {
			return errors.New("The company needs at least one branch.")
		}
		if in.Table == "tbl_employee" && num(in.Key) == u.ID {
			return errors.New("You cannot delete your own account.")
		}
		for _, ref := range t.refs {
			rt, col, _ := strings.Cut(ref, ".")
			n := 0
			for _, x := range tb[rt] {
				if str(x[col]) == id {
					n++
				}
			}
			if n > 0 {
				return fmt.Errorf("This record is used by %d other entries, so it cannot be deleted.", n)
			}
		}
		tb[in.Table] = append(tb[in.Table][:i], tb[in.Table][i+1:]...)
		return nil
	})
	done(w, err, true)
}

func without(rows []Row, col, val string) []Row {
	out := []Row{}
	for _, r := range rows {
		if str(r[col]) != val {
			out = append(out, r)
		}
	}
	return out
}

func (s *server) deleteDocument(u user, name, id string) error {
	if u.Role == roleMAN {
		return errors.New("Your role can view records but not change them.")
	}
	return s.st.mutate(func(tb map[string][]Row) error {
		pk, conf := "id_mvoucher", "confirm_mvoucher"
		if name == "tbl_minv" {
			pk, conf = "id_minv", "confirm_minv"
		}
		i := find(tb[name], pk, id)
		if i < 0 || !u.may(tb[name][i]["br_"+name[4:]]) {
			return errors.New("That record no longer exists.")
		}
		if num(tb[name][i][conf]) == 1 && u.Role != roleFC {
			return errors.New("Only the Financial Controller can delete a posted entry.")
		}
		funds := fundBalances(tb)
		tb[name] = append(tb[name][:i], tb[name][i+1:]...)
		if name == "tbl_minv" {
			tb["tbl_sinv"] = without(tb["tbl_sinv"], "minv_sinv", id)
		} else {
			tb["tbl_svoucher"] = without(tb["tbl_svoucher"], "mv_svoucher", id)
			tb["tbl_sivoucher"] = without(tb["tbl_sivoucher"], "mv_sivoucher", id)
			tb["tbl_stvoucher"] = without(tb["tbl_stvoucher"], "mv_stvoucher", id)
			if err := syncContra(tb, id); err != nil {
				return err
			}
			return guardFunds(funds, tb)
		}
		return nil
	})
}

var voucherPrefix = map[int]string{1: "PV", 2: "JV", 3: "SA", 4: "RC", 5: "AC", 6: "CJ", 7: "PA", 8: "SR", 9: "PR", 10: "SJ"}

// newID returns prefix + a zero-padded sequence one higher than the highest existing one.
func newID(rows []Row, pk, prefix string, width int) (string, error) {
	m := 0
	for _, r := range rows {
		id := str(r[pk])
		if strings.HasPrefix(id, prefix) && len(id) == len(prefix)+width {
			m = max(m, int(num(id[len(prefix):])))
		}
	}
	if m+1 >= int(math.Pow10(width)) {
		return "", errors.New("No numbers are left for that date. Choose another date.")
	}
	return fmt.Sprintf("%s%0*d", prefix, width, m+1), nil
}

// lines replaces the detail rows of one document.
func lines(tb map[string][]Row, name, fk, id string, in []Row) error {
	t := schema[name]
	next := nextNum(tb[name], t.pk)
	old := map[string]bool{}
	for _, r := range tb[name] {
		if str(r[fk]) == id {
			old[str(r[t.pk])] = true
		}
	}
	out := without(tb[name], fk, id)
	for n, l := range in {
		row, err := clean(name, l)
		if err != nil {
			return fmt.Errorf("Line %d: %w", n+1, err)
		}
		row[fk] = id
		if k := str(l[t.pk]); old[k] {
			row[t.pk] = num(k)
			delete(old, k)
		} else {
			row[t.pk] = next
			next++
		}
		out = append(out, row)
	}
	sortRows(out, t.pk)
	tb[name] = out
	return nil
}

func exists(tb map[string][]Row, name string, v any) bool {
	return find(tb[name], schema[name].pk, str(v)) >= 0
}

func (s *server) saveVoucher(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		ID     string `json:"id"`
		Header Row    `json:"header"`
		Acc    []Row  `json:"acc"`
		Stock  []Row  `json:"stock"`
		Items  []Row  `json:"items"`
		Contra string `json:"contra"` // bank account to post the other side of a cash entry to
	}
	if !body(w, r, &in) {
		return
	}
	if u.Role == roleMAN {
		fail(w, 403, "Your role can view records but not change them.")
		return
	}
	h, err := clean("tbl_mvoucher", in.Header)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	vt := int(num(h["vtype_mvoucher"]))
	if voucherPrefix[vt] == "" || h["date_mvoucher"] == nil {
		fail(w, 400, "Choose a voucher type and date.")
		return
	}
	id := in.ID
	err = s.st.mutate(func(tb map[string][]Row) error {
		rows := tb["tbl_mvoucher"]
		funds := fundBalances(tb)
		if err := checkGiving(tb, u, id, in.Acc); err != nil {
			return err
		}
		i := -1
		if id != "" {
			if i = find(rows, "id_mvoucher", id); i < 0 || !u.may(rows[i]["br_mvoucher"]) {
				return errors.New("That voucher no longer exists.")
			}
			o := rows[i]
			if num(o["confirm_mvoucher"]) == 1 && u.Role != roleFC && u.Role != roleSAC {
				return errors.New("This voucher is posted. Only a Senior Accountant or the Financial Controller can amend it.")
			}
			if int(num(o["vtype_mvoucher"])) != vt {
				return errors.New("The voucher type cannot be changed.")
			}
			h["emp_mvoucher"], h["exnote_mvoucher"] = o["emp_mvoucher"], o["exnote_mvoucher"]
		}
		// A contra always belongs to the branch of its cash voucher.
		src := -1
		if vt == vtContra && str(h["inv_mvoucher"]) != "" {
			src = find(rows, "id_mvoucher", str(h["inv_mvoucher"]))
		}
		if src >= 0 {
			if !u.may(rows[src]["br_mvoucher"]) {
				return errors.New("That cash voucher belongs to another branch.")
			}
			h["br_mvoucher"] = rows[src]["br_mvoucher"]
		} else if err := setBranch(tb, u, h, "br_mvoucher"); err != nil {
			return err
		}
		if i < 0 {
			d := str(h["date_mvoucher"])
			var err error
			// Leftover lines of removed vouchers keep their number reserved.
			used := append([]Row{}, rows...)
			for _, l := range tb["tbl_svoucher"] {
				used = append(used, Row{"id_mvoucher": l["mv_svoucher"]})
			}
			if id, err = newID(used, "id_mvoucher", voucherPrefix[vt]+d[2:4]+d[5:7]+d[8:10], 4); err != nil {
				return err
			}
			h["emp_mvoucher"] = u.ID
		}
		h["id_mvoucher"] = id
		h["lamo_mvoucher"] = time.Now().Format("2006-01-02 15:04:05")

		dr, cr, used := 0.0, 0.0, 0
		for n, l := range in.Acc {
			if !exists(tb, "tbl_accounts", l["acc_svoucher"]) {
				return fmt.Errorf("Account line %d: choose an account.", n+1)
			}
			if num(l["forex_svoucher"]) <= 0 {
				return fmt.Errorf("Account line %d: the exchange rate must be above zero.", n+1)
			}
			d, c := num(l["damt_svoucher"]), num(l["camt_svoucher"])
			if d != 0 && c != 0 {
				return fmt.Errorf("Account line %d: enter a debit or a credit, not both.", n+1)
			}
			if d != 0 || c != 0 {
				used++
			}
			dr += d * num(l["forex_svoucher"])
			cr += c * num(l["forex_svoucher"])
		}
		for n, l := range in.Stock {
			if !exists(tb, "tbl_products", l["pro_sivoucher"]) {
				return fmt.Errorf("Stock line %d: choose a product.", n+1)
			}
		}
		for n, l := range in.Items {
			if !exists(tb, "tbl_items", l["item_stvoucher"]) {
				return fmt.Errorf("Item line %d: choose an item.", n+1)
			}
		}
		if num(h["confirm_mvoucher"]) == 1 {
			if num(h["cancell_mvoucher"]) != 1 && (used < 2 && !(vt == 5 || vt == 10)) {
				return errors.New("A voucher needs at least one debit and one credit before it can be posted.")
			}
			if math.Abs(dr-cr) >= 0.005 && vt != 5 {
				return fmt.Errorf("Debits (%.2f) and credits (%.2f) must be equal before posting. Difference: %.2f", dr, cr, dr-cr)
			}
		}
		if i < 0 {
			tb["tbl_mvoucher"] = append(rows, h)
		} else {
			rows[i] = h
		}
		keepCleared(tb["tbl_svoucher"], id, in.Acc)
		if err := lines(tb, "tbl_svoucher", "mv_svoucher", id, in.Acc); err != nil {
			return err
		}
		if err := lines(tb, "tbl_sivoucher", "mv_sivoucher", id, in.Stock); err != nil {
			return err
		}
		if err := lines(tb, "tbl_stvoucher", "mv_stvoucher", id, in.Items); err != nil {
			return err
		}
		if err := syncContra(tb, id); err != nil {
			return err
		}
		// Posting cash that has no bank side yet: enter it in the same save.
		if in.Contra != "" && contraOf(tb, id) < 0 && len(cashMoves(tb, tb["tbl_mvoucher"][find(tb["tbl_mvoucher"], "id_mvoucher", id)])) > 0 {
			if err := addContra(tb, id, in.Contra, "", "", u.ID); err != nil {
				return err
			}
		}
		return guardFunds(funds, tb)
	})
	done(w, err, map[string]string{"id": id})
}

// keepCleared carries the bank-reconciliation tick over to unchanged lines. A new line,
// or one whose account or amount changed, has to be checked against the statement again.
func keepCleared(all []Row, id string, in []Row) {
	old := map[string]Row{}
	for _, r := range all {
		if str(r["mv_svoucher"]) == id {
			old[str(r["id_svoucher"])] = r
		}
	}
	for _, l := range in {
		o := old[str(l["id_svoucher"])]
		same := o != nil && str(o["acc_svoucher"]) == str(l["acc_svoucher"])
		for _, c := range []string{"damt_svoucher", "camt_svoucher", "forex_svoucher"} {
			same = same && num(o[c]) == num(l[c])
		}
		l["br_svoucher"] = 0.0
		if same {
			l["br_svoucher"] = num(o["br_svoucher"])
		}
	}
}

// reconcile ticks or unticks ledger lines as having appeared on the bank statement.
func (s *server) reconcile(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		IDs     []float64 `json:"ids"`
		Cleared bool      `json:"cleared"`
	}
	if !body(w, r, &in) {
		return
	}
	if u.Role > 2 {
		fail(w, 403, "Only accountants and the Financial Controller can reconcile.")
		return
	}
	err := s.st.mutate(func(tb map[string][]Row) error {
		posted := map[string]bool{}
		for _, v := range tb["tbl_mvoucher"] {
			if num(v["confirm_mvoucher"]) == 1 && num(v["cancell_mvoucher"]) != 1 && u.may(v["br_mvoucher"]) {
				posted[str(v["id_mvoucher"])] = true
			}
		}
		want := map[float64]bool{}
		for _, id := range in.IDs {
			want[id] = true
		}
		rows := tb["tbl_svoucher"]
		for i, l := range rows {
			if id := num(l["id_svoucher"]); want[id] && posted[str(l["mv_svoucher"])] {
				c := copyRow(l)
				c["br_svoucher"] = 0.0
				if in.Cleared {
					c["br_svoucher"] = 1.0
				}
				rows[i] = c
				delete(want, id)
			}
		}
		if len(want) > 0 {
			return errors.New("Some lines no longer exist or are not posted. Refresh and try again.")
		}
		return nil
	})
	done(w, err, true)
}

func (s *server) saveInvoice(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		ID     string `json:"id"`
		Header Row    `json:"header"`
		Lines  []Row  `json:"lines"`
	}
	if !body(w, r, &in) {
		return
	}
	if u.Role == roleMAN {
		fail(w, 403, "Your role can view records but not change them.")
		return
	}
	h, err := clean("tbl_minv", in.Header)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	typ := int(num(h["type_minv"]))
	if (typ != 1 && typ != 2) || h["date_minv"] == nil {
		fail(w, 400, "Choose a type and date.")
		return
	}
	id := in.ID
	err = s.st.mutate(func(tb map[string][]Row) error {
		rows := tb["tbl_minv"]
		i := -1
		if id != "" {
			if i = find(rows, "id_minv", id); i < 0 || !u.may(rows[i]["br_minv"]) {
				return errors.New("That document no longer exists.")
			}
			if num(rows[i]["confirm_minv"]) == 1 && u.Role != roleFC && u.Role != roleSAC {
				return errors.New("This document is posted. Only a Senior Accountant or the Financial Controller can amend it.")
			}
			h["emp_minv"] = rows[i]["emp_minv"]
		}
		if err := setBranch(tb, u, h, "br_minv"); err != nil {
			return err
		}
		if i < 0 {
			d := str(h["date_minv"])
			p := map[int]string{1: "S", 2: "P"}[typ]
			var err error
			if id, err = newID(rows, "id_minv", p+d[2:4]+d[5:7], 5); err != nil {
				return err
			}
			h["emp_minv"] = u.ID
		}
		for n, l := range in.Lines {
			if !exists(tb, "tbl_products", l["prod_sinv"]) {
				return fmt.Errorf("Line %d: choose a product.", n+1)
			}
		}
		h["id_minv"] = id
		h["lamo_minv"] = time.Now().Format("2006-01-02 15:04:05")
		if i < 0 {
			tb["tbl_minv"] = append(rows, h)
		} else {
			rows[i] = h
		}
		return lines(tb, "tbl_sinv", "minv_sinv", id, in.Lines)
	})
	done(w, err, map[string]string{"id": id})
}

func (s *server) password(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if !body(w, r, &in) {
		return
	}
	err := s.st.mutate(func(tb map[string][]Row) error {
		i := find(tb["tbl_employee"], "id_employee", str(u.ID))
		if !checkPassword(in.Old, str(tb["tbl_employee"][i]["pw_hash"])) {
			return errors.New("The current password is wrong.")
		}
		if len(in.New) < 6 {
			return errors.New("Use at least 6 characters.")
		}
		row := copyRow(tb["tbl_employee"][i])
		row["pw_hash"] = hashPassword(in.New)
		tb["tbl_employee"][i] = row
		return nil
	})
	done(w, err, true)
}

func (s *server) downloadBackup(w http.ResponseWriter, r *http.Request, u user) {
	if u.Role != roleFC {
		fail(w, 403, "Only the Financial Controller can download a backup.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="eaglsark-church-backup-`+time.Now().Format("2006-01-02")+`.json"`)
	json.NewEncoder(w).Encode(s.st.data)
}

// importFile restores a backup made by this edition, replacing all data.
func (s *server) importFile(w http.ResponseWriter, r *http.Request, u user) {
	if u.Role != roleFC {
		fail(w, 403, "Only the Financial Controller can import data.")
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512<<20))
	if err != nil {
		fail(w, 400, "The file could not be read or is too large.")
		return
	}
	var d Data
	if json.Unmarshal(b, &d) != nil || str(d.Meta["edition"]) != "church" || d.Tables["tbl_accounts"] == nil || d.Tables["tbl_branch"] == nil || d.Tables["tbl_fund"] == nil {
		fail(w, 400, "Restore stopped: this is not a backup from this program.")
		return
	}
	admin := false
	for _, e := range d.Tables["tbl_employee"] {
		admin = admin || (int(num(e["gp_employee"])) == roleFC && str(e["pw_hash"]) != "")
	}
	if !admin {
		fail(w, 400, "Import stopped: the file has no Financial Controller login, so nobody could administer it.")
		return
	}
	if err := s.st.backup("before-import"); err != nil {
		fail(w, 500, "Could not back up the current data, so nothing was imported.")
		return
	}
	old := s.st.data
	s.st.data = d
	if err := s.st.save(); err != nil {
		s.st.data = old
		fail(w, 500, "Could not save the imported data.")
		return
	}
	s.mu.Lock()
	s.sessions = map[string]*session{}
	s.mu.Unlock()
	reply(w, d.Meta)
}

// may reports whether the user can work with a record of the given branch.
func (u user) may(branch any) bool { return u.Branch == 0 || num(branch) == u.Branch }

// setBranch stamps a record with its branch: fixed for a branch user, chosen by everyone else.
func setBranch(tb map[string][]Row, u user, row Row, col string) error {
	if u.Branch != 0 {
		row[col] = u.Branch
	} else if !exists(tb, "tbl_branch", row[col]) {
		return errors.New("Choose a branch.")
	}
	return nil
}

// visible limits entries to the user's branch. Lists such as accounts and contacts are shared.
func visible(all map[string][]Row, u user) map[string][]Row {
	if u.Branch == 0 {
		return all
	}
	out := map[string][]Row{}
	for k, v := range all {
		out[k] = v
	}
	keep := func(name string, ok func(Row) bool) {
		list := []Row{}
		for _, r := range all[name] {
			if ok(r) {
				list = append(list, r)
			}
		}
		out[name] = list
	}
	own := func(head, pk, col string) map[string]bool {
		keep(head, func(r Row) bool { return u.may(r[col]) })
		ids := map[string]bool{}
		for _, r := range out[head] {
			ids[str(r[pk])] = true
		}
		return ids
	}
	v := own("tbl_mvoucher", "id_mvoucher", "br_mvoucher")
	for _, name := range []string{"tbl_svoucher", "tbl_sivoucher", "tbl_stvoucher"} {
		fk := "mv_" + name[4:]
		keep(name, func(r Row) bool { return v[str(r[fk])] })
	}
	o := own("tbl_minv", "id_minv", "br_minv")
	keep("tbl_sinv", func(r Row) bool { return o[str(r["minv_sinv"])] })
	keep("tbl_exnote", func(r Row) bool { return u.may(r["br_exnote"]) })
	named := map[string]bool{}
	for _, l := range out["tbl_svoucher"] {
		named[str(l["member_svoucher"])] = true
	}
	keep("tbl_member", func(r Row) bool { return u.may(r["br_member"]) || named[str(r["id_member"])] })
	keep("tbl_fifo", func(Row) bool { return false })
	return out
}
