package main

// Проверка клиентов по перечням.
//
// Когда запускается: при старте демона и после каждого прогона скачивания,
// но реально работает, только если изменился «отпечаток» входных данных —
// файл клиентов или любой из трёх перечней. Так новая выгрузка перечня или
// новая версия списка клиентов дают ровно одну проверку и одно письмо.
//
// Уровни результата по физлицу и перечню:
//   СОВПАДЕНИЕ        — совпал ИНН, СНИЛС или паспорт; либо ФИО целиком + дата
//                       рождения (или год, если в перечне есть только год).
//   ТРЕБУЕТ ПРОВЕРКИ  — ФИО совпало, но дату сравнить нельзя (нет у клиента
//                       или в перечне); фамилия + имя + дата рождения при
//                       другом отчестве; фамилия + дата рождения при другом
//                       имени (типичная опечатка).
//   ПРЕДУПРЕЖДЕНИЕ    — имя другое, но совпали дата рождения и адрес; либо
//                       совпал весь адрес, включая квартиру; либо тёзка с
//                       другой датой рождения живёт в том же доме.
//   нет               — всё остальное. Полные тёзки с другой датой рождения
//                       совпадением не считаются, но перечисляются на листе
//                       «Совпадения» для сведения.
// Уровни для юрлиц — в orgs.go.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	LevelNone     = 0
	LevelNamesake = 1 // тёзка, ДР отличается — только для сведения
	LevelWarning  = 2 // совпали адрес и дата рождения (или весь адрес), но не имя
	LevelPossible = 3
	LevelMatch    = 4
)

// checkRules — версия правил сверки. Входит в отпечаток: после обновления
// правил тот же список проверяется заново.
const checkRules = "rules-3"

// Hit — найденная связь клиента с лицом или организацией из перечня.
type Hit struct {
	List   *ListData
	Person ListPerson // если Org == nil
	Org    *ListOrg
	Level  int
	Why    []string
}

// ClientResult — итог по одному клиенту.
type ClientResult struct {
	Customer Customer
	Hits     []Hit
}

// Level — наихудший уровень по перечню key ("" — по всем).
func (r ClientResult) Level(key string) int { return hitsLevel(r.Hits, key) }

func hitsLevel(hits []Hit, key string) int {
	lvl := LevelNone
	for _, h := range hits {
		if (key == "" || h.List.Key == key) && h.Level > lvl {
			lvl = h.Level
		}
	}
	return lvl
}

// CheckResult — итог проверки.
type CheckResult struct {
	At          time.Time
	ClientsFile string
	OutputDir   string
	Lists       []*ListData
	Results     []ClientResult
	Orgs        []OrgResult
	Issues      []Issue
	Matches     int // клиентов с совпадением
	Possible    int // клиентов, требующих проверки
	Warnings    int // клиентов с предупреждением
	ReportPath  string
}

// ---------- сопоставление ----------

func tokens(s string) []string { return strings.Fields(s) }

func containsAll(have []string, want ...string) bool {
	set := map[string]int{}
	for _, h := range have {
		set[h]++
	}
	for _, w := range want {
		if w == "" {
			continue
		}
		if set[w] == 0 {
			return false
		}
		set[w]--
	}
	return true
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// MatchClient сверяет клиента с одним лицом из перечня.
func MatchClient(c Customer, p ListPerson, oon bool) (int, []string) {
	var why []string
	strong := false
	if c.INN != "" && contains(p.INNs, c.INN) {
		why = append(why, "ИНН")
		strong = true
	}
	if c.SNILS != "" && contains(p.SNILSs, c.SNILS) {
		why = append(why, "СНИЛС")
		strong = true
	}
	if len(c.Passport) >= 6 && contains(p.Docs, c.Passport) {
		why = append(why, "паспорт")
		strong = true
	}

	// Имя.
	nameExact := false   // ФИО целиком
	nameSurName := false // фамилия + имя (отчество другое, отсутствует или порядок иной)
	for _, n := range p.Names {
		if c.normFull != "" && n == c.normFull {
			nameExact = true
			break
		}
	}
	if !nameExact && c.normSurname != "" && c.normName != "" {
		for _, n := range p.Names {
			t := tokens(n)
			if oon {
				// В перечне ООН порядок частей имени произвольный.
				if containsAll(t, c.normSurname, c.normName) {
					nameSurName = true
				}
			} else if len(t) >= 2 && t[0] == c.normSurname && t[1] == c.normName {
				nameSurName = true
			}
			if nameSurName {
				break
			}
		}
	}
	surnameEq := c.normSurname != "" && (contains(p.Surnames, c.normSurname) ||
		(oon && func() bool {
			for _, n := range p.Names {
				if contains(tokens(n), c.normSurname) {
					return true
				}
			}
			return false
		}()))

	// Дата рождения.
	dobEq, yearEq, dobKnownDiff := false, false, false
	if c.DOB != "" {
		if contains(p.DOBs, c.DOB) {
			dobEq = true
		} else if len(p.DOBs) > 0 {
			dobKnownDiff = true
			// год совпал, а дата нет — всё равно «другая дата»
		} else if len(p.Years) > 0 {
			if contains(p.Years, c.DOB[:4]) {
				yearEq = true
			} else {
				dobKnownDiff = true
			}
		}
	}
	dobUnknown := !dobEq && !yearEq && !dobKnownDiff

	switch {
	case nameExact:
		why = append(why, "ФИО")
	case nameSurName:
		why = append(why, "фамилия и имя")
	case surnameEq && dobEq:
		why = append(why, "фамилия")
	}
	if dobEq {
		why = append(why, "дата рождения")
	} else if yearEq {
		why = append(why, "год рождения")
	}

	addr, _ := bestAddr(c.Addrs, p.Addrs)
	// Дата рождения редко совпадает случайно, поэтому с ней достаточно улицы;
	// без неё нужен дом.
	if addr >= AddrHouse || (addr == AddrStreet && dobEq) {
		why = append(why, addrWhy(addr))
	}

	switch {
	case strong:
		return LevelMatch, why
	case nameExact && (dobEq || yearEq):
		return LevelMatch, why
	case nameSurName && dobEq:
		return LevelPossible, why
	case nameExact && dobUnknown:
		return LevelPossible, append(why, "дату рождения сравнить нельзя")
	case nameSurName && (yearEq || dobUnknown):
		return LevelPossible, append(why, "дату рождения сравнить нельзя")
	case surnameEq && dobEq:
		return LevelPossible, why
	case (nameExact || nameSurName) && dobKnownDiff && addr >= AddrHouse:
		return LevelWarning, append(why, "дата рождения другая")
	case nameExact && dobKnownDiff:
		return LevelNamesake, append(why, "дата рождения другая")
	case dobEq && addr >= AddrStreet, yearEq && addr >= AddrHouse:
		return LevelWarning, append(why, "ФИО другое")
	case addr == AddrFull && dobKnownDiff:
		return LevelWarning, append(why, "ФИО и дата рождения другие")
	case addr == AddrFull:
		return LevelWarning, append(why, "ФИО другое, дату рождения сравнить нельзя")
	}
	return LevelNone, nil
}

// listIndex — индекс перечня: ключ -> номера лиц. Ключи — слова имён
// (покрывают фамилию в любом порядке и другие имена), ИНН, СНИЛС, документы,
// дата рождения и улица с домом.
type listIndex map[string][]int

func buildIndex(persons []ListPerson) listIndex {
	idx := listIndex{}
	add := func(k string, i int) {
		if k == "" {
			return
		}
		if l := idx[k]; len(l) > 0 && l[len(l)-1] == i {
			return
		}
		idx[k] = append(idx[k], i)
	}
	for i, p := range persons {
		for _, n := range p.Names {
			for _, w := range tokens(n) {
				add("n:"+w, i)
			}
		}
		for _, sn := range p.Surnames {
			add("n:"+sn, i)
		}
		for _, v := range p.INNs {
			add("i:"+v, i)
		}
		for _, v := range p.SNILSs {
			add("s:"+v, i)
		}
		for _, v := range p.Docs {
			add("d:"+v, i)
		}
		if len(p.Addrs) > 0 { // без адреса дата рождения сама по себе ничего не даёт
			for _, v := range p.DOBs {
				add("b:"+v, i)
			}
		}
		for _, a := range p.Addrs {
			for _, k := range a.indexKeys() {
				add(k, i)
			}
		}
	}
	return idx
}

func (idx listIndex) candidates(c Customer) []int {
	seen := map[int]bool{}
	var out []int
	first := ""
	if f := tokens(c.normSurname); len(f) > 0 {
		first = f[0] // «ПЕТРОВ ВОДКИН» ищем по «ПЕТРОВ»: в индексе отдельные слова
	}
	keys := []string{"n:" + first, "i:" + c.INN, "s:" + c.SNILS, "d:" + c.Passport}
	if len(c.Addrs) > 0 {
		keys = append(keys, "b:"+c.DOB)
	}
	for _, a := range c.Addrs {
		keys = append(keys, a.indexKeys()...)
	}
	for _, k := range keys {
		if len(k) <= 2 {
			continue
		}
		for _, i := range idx[k] {
			if !seen[i] {
				seen[i] = true
				out = append(out, i)
			}
		}
	}
	sort.Ints(out)
	return out
}

// matchPersons сверяет одного человека с лицами перечня.
func matchPersons(c Customer, l *ListData, idx listIndex) []Hit {
	var hits []Hit
	seen := map[string]int{}
	for _, pi := range idx.candidates(c) {
		p := l.Persons[pi]
		lvl, why := MatchClient(c, p, l.Key == "oon")
		if lvl == LevelNone {
			continue
		}
		h := Hit{List: l, Person: p, Level: lvl, Why: why}
		key := p.ID + "|" + p.Display
		if at, dup := seen[key]; dup { // одно лицо в нескольких решениях МВК
			if lvl > hits[at].Level {
				hits[at] = h
			}
			continue
		}
		seen[key] = len(hits)
		hits = append(hits, h)
	}
	return hits
}

func sortHits(hits []Hit) {
	sort.SliceStable(hits, func(a, b int) bool { return hits[a].Level > hits[b].Level })
}

func buildIndexes(lists []*ListData) []listIndex {
	indexes := make([]listIndex, len(lists))
	for i, l := range lists {
		if l.Err == nil {
			indexes[i] = buildIndex(l.Persons)
		}
	}
	return indexes
}

// RunMatching сверяет всех клиентов со всеми перечнями.
func RunMatching(clients []Customer, lists []*ListData) []ClientResult {
	return matchClients(clients, lists, buildIndexes(lists))
}

func matchClients(clients []Customer, lists []*ListData, indexes []listIndex) []ClientResult {
	results := make([]ClientResult, len(clients))
	for i, c := range clients {
		results[i].Customer = c
		for li, l := range lists {
			if l.Err == nil {
				results[i].Hits = append(results[i].Hits, matchPersons(c, l, indexes[li])...)
			}
		}
		sortHits(results[i].Hits)
	}
	return results
}

// matchOrgs сверяет организации; ИП — ещё и с физлицами.
func matchOrgs(orgs []OrgClient, lists []*ListData, indexes []listIndex) []OrgResult {
	results := make([]OrgResult, len(orgs))
	for i, o := range orgs {
		res := &results[i]
		res.Org = o
		for li, l := range lists {
			if l.Err != nil {
				continue
			}
			seen := map[string]int{}
			for oi := range l.Orgs {
				p := &l.Orgs[oi]
				lvl, why := MatchOrg(o, *p)
				if lvl == LevelNone {
					continue
				}
				h := Hit{List: l, Org: p, Level: lvl, Why: why}
				key := p.ID + "|" + p.Display
				if at, dup := seen[key]; dup {
					if lvl > res.Hits[at].Level {
						res.Hits[at] = h
					}
					continue
				}
				seen[key] = len(res.Hits)
				res.Hits = append(res.Hits, h)
			}
			if o.person != nil {
				res.Hits = append(res.Hits, matchPersons(*o.person, l, indexes[li])...)
			}
		}
		sortHits(res.Hits)
	}
	return results
}

// ---------- отпечаток входных данных ----------

// fileFingerprint — отпечаток по содержимому, а не по пути и времени:
// копия того же перечня в новой папке прогона не должна запускать
// повторную проверку клиентов и слать ещё одно письмо.
func fileFingerprint(path string) string {
	h, err := sha256File(path)
	if err != nil {
		return path + ":нет"
	}
	return h
}

// checkFingerprint учитывает содержимое файла клиентов и версии перечней.
func checkFingerprint(clientsFile string, base string) string {
	h := sha256.New()
	h.Write([]byte(checkRules + "|"))
	if data, err := os.ReadFile(clientsFile); err == nil {
		h.Write(data)
	}
	for _, spec := range checkLists {
		p, err := FindLatestListFile(base, spec)
		if err != nil {
			p = spec.Key + ":нет"
		}
		h.Write([]byte("|" + fileFingerprint(p)))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ---------- запуск ----------

// RunClientCheck выполняет проверку, если изменились входные данные (или force).
// Состояние читает и сохраняет сам: вызывается после runOnce, которое
// state.json уже записало.
func RunClientCheck(cfg Config, force bool) error {
	if !cfg.CheckEnabled {
		return nil
	}
	if _, err := os.Stat(cfg.CheckFile); err != nil {
		if os.IsNotExist(err) {
			log.Printf("проверка клиентов: файл %s не найден, пропускаем", cfg.CheckFile)
			return nil
		}
		return fmt.Errorf("проверка клиентов: %w", err)
	}

	state, err := LoadState(cfg.OutputDir)
	if err != nil {
		log.Printf("проверка клиентов: state.json не прочитан (%v)", err)
	}
	fp := checkFingerprint(cfg.CheckFile, cfg.OutputDir)
	if !force && fp == state.Check.Fingerprint {
		log.Printf("проверка клиентов: ни список клиентов, ни перечни не менялись — проверка не нужна")
		return nil
	}

	started := time.Now()
	res, err := CheckClients(cfg)
	if err != nil {
		if merr := sendMail(cfg, "rosfin: ОШИБКА проверки клиентов",
			"Проверку клиентов выполнить не удалось:\r\n"+err.Error()+"\r\n\r\nФайл: "+cfg.CheckFile+"\r\n"); merr != nil {
			log.Printf("почта: %v", merr)
		}
		// Отпечаток не сохраняем: при следующем запуске попробуем снова.
		return err
	}
	log.Printf("проверка клиентов: физлиц %d, юрлиц %d, совпадений %d, требуют проверки %d, предупреждений %d, замечаний %d, отчёт %s (%s)",
		len(res.Results), len(res.Orgs), res.Matches, res.Possible, res.Warnings, len(res.Issues), res.ReportPath, time.Since(started).Round(time.Millisecond))

	subject, body := checkMail(res)
	var atts []MailAttachment
	if cfg.CheckAttach {
		if data, err := os.ReadFile(res.ReportPath); err == nil {
			atts = append(atts, MailAttachment{
				Name:        filepath.Base(res.ReportPath),
				ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
				Data:        data,
			})
		}
	}
	if err := sendMailWith(cfg, subject, body, atts); err != nil {
		log.Printf("почта: не удалось отправить итог проверки клиентов: %v", err)
	}

	// Перечитываем состояние перед записью — его могли обновить.
	state, _ = LoadState(cfg.OutputDir)
	state.Check = CheckState{
		Fingerprint: fp,
		LastRun:     res.At.Format(time.RFC3339),
		LastReport:  res.ReportPath,
		Matches:     res.Matches,
		Possible:    res.Possible,
		Warnings:    res.Warnings,
	}
	if err := SaveState(cfg.OutputDir, state); err != nil {
		log.Printf("предупреждение: не удалось сохранить state.json: %v", err)
	}
	return nil
}

// CheckClients читает данные, сверяет и пишет отчёт.
func CheckClients(cfg Config) (*CheckResult, error) {
	res := &CheckResult{At: time.Now(), ClientsFile: cfg.CheckFile, OutputDir: cfg.OutputDir}

	clients, orgs, issues, err := ReadClients(cfg.CheckFile)
	if err != nil {
		return nil, fmt.Errorf("список клиентов %s: %w", filepath.Base(cfg.CheckFile), err)
	}
	if len(clients)+len(orgs) == 0 {
		return nil, fmt.Errorf("в файле %s не найдено ни одного клиента", filepath.Base(cfg.CheckFile))
	}
	res.Issues = issues

	res.Lists = LoadCheckLists(cfg.OutputDir)
	okLists := 0
	for _, l := range res.Lists {
		if l.Err != nil {
			log.Printf("проверка клиентов: %s: %v", l.Short, l.Err)
		} else {
			okLists++
			log.Printf("проверка клиентов: %s от %s — физлиц %d, юрлиц %d (%s)", l.Short, l.Date, len(l.Persons), len(l.Orgs), l.File)
		}
	}
	if okLists == 0 {
		return nil, fmt.Errorf("не удалось загрузить ни один перечень")
	}

	indexes := buildIndexes(res.Lists)
	res.Results = matchClients(clients, res.Lists, indexes)
	res.Orgs = matchOrgs(orgs, res.Lists, indexes)
	count := func(lvl int) {
		switch lvl {
		case LevelMatch:
			res.Matches++
		case LevelPossible:
			res.Possible++
		case LevelWarning:
			res.Warnings++
		}
	}
	for _, r := range res.Results {
		count(r.Level(""))
	}
	for _, r := range res.Orgs {
		count(r.Level(""))
	}

	data, err := BuildReport(res)
	if err != nil {
		return nil, fmt.Errorf("отчёт: %w", err)
	}
	dir := cfg.CheckReportDir
	if dir == "" {
		// Отчёт кладём в самую свежую папку прогона — рядом с перечнями,
		// по которым проверяли. Если папок прогонов ещё нет — рядом со списком.
		if runs, err := runDirsDesc(cfg.OutputDir); err == nil && len(runs) > 0 {
			dir = filepath.Join(cfg.OutputDir, runs[0])
		} else {
			dir = filepath.Dir(cfg.CheckFile)
		}
	}
	res.ReportPath = reportPath(dir, res.At)
	if err := writeFileAtomic(res.ReportPath, data); err != nil {
		return nil, err
	}
	return res, nil
}

// reportPath: Отчёт_о_проверке_ДД-ММ-ГГГГ.xlsx, при повторе за день — с временем.
func reportPath(dir string, at time.Time) string {
	p := filepath.Join(dir, "Отчёт_о_проверке_"+at.Format("02-01-2006")+".xlsx")
	if _, err := os.Stat(p); err == nil {
		p = filepath.Join(dir, "Отчёт_о_проверке_"+at.Format("02-01-2006_15-04")+".xlsx")
	}
	return p
}

// ---------- отчёт ----------

func ruDate(iso string) string {
	if t, err := time.Parse("2006-01-02", iso); err == nil {
		return t.Format("02.01.2006")
	}
	return iso
}

// who — кто в перечне: имя и дата рождения.
func (h Hit) who() string {
	if h.Org != nil {
		return h.Org.Display
	}
	who := h.Person.Display
	if len(h.Person.DOBs) > 0 {
		var ds []string
		for _, d := range h.Person.DOBs {
			ds = append(ds, ruDate(d))
		}
		who += ", ДР " + strings.Join(ds, " / ")
	} else if len(h.Person.Years) > 0 {
		who += ", год рожд. " + strings.Join(h.Person.Years, " / ")
	}
	return who
}

func (h Hit) id() string {
	if h.Org != nil {
		return h.Org.ID
	}
	return h.Person.ID
}

func (h Hit) addrs() []Address {
	if h.Org != nil {
		return h.Org.Addrs
	}
	return h.Person.Addrs
}

func hitText(h Hit) string {
	s := h.who()
	if id := h.id(); id != "" {
		s += " (№ " + id + ")"
	}
	return s + "; " + "признаки: " + strings.Join(h.Why, ", ")
}

func levelName(lvl int) (string, int) {
	switch lvl {
	case LevelMatch:
		return "СОВПАДЕНИЕ", StMatch
	case LevelPossible:
		return "требует проверки", StPossible
	case LevelWarning:
		return "предупреждение", StWarn
	}
	return "для сведения", StCell
}

func cellFor(hits []Hit, l *ListData) WCell {
	if l.Err != nil {
		return WCell{Text: "не проверено: перечень недоступен", Style: StPossible}
	}
	var lines []string
	for _, h := range hits { // отсортированы от худшего уровня
		if h.List.Key != l.Key || h.Level < LevelWarning {
			continue
		}
		name, _ := levelName(h.Level)
		r := []rune(name)
		lines = append(lines, strings.ToUpper(string(r[0]))+string(r[1:])+": "+hitText(h))
	}
	if len(lines) == 0 {
		return WCell{Text: "Совпадений не выявлено", Style: StOK}
	}
	_, style := levelName(hitsLevel(hits, l.Key))
	return WCell{Text: strings.Join(lines, "\n"), Style: style}
}

// listHeaders — заголовки колонок с перечнями.
func listHeaders(lists []*ListData) []WCell {
	var out []WCell
	for _, l := range lists {
		t := l.Title
		if l.Date != "" {
			t += " от " + l.Date
		}
		out = append(out, WCell{Text: t, Style: StHeader})
	}
	return out
}

// orgSheet — лист результатов по юрлицам.
func orgSheet(res *CheckResult) *WSheet {
	sh := &WSheet{Name: "Юридические лица", Widths: []float64{5, 34, 14, 17, 34}, Heights: map[int]float64{}}
	for range res.Lists {
		sh.Widths = append(sh.Widths, 38)
	}
	last := colName(4 + len(res.Lists))
	r := sh.Add(WCell{Text: "Результаты проверки юридических лиц", Style: StTitle})
	sh.Merges = append(sh.Merges, fmt.Sprintf("A%d:%s%d", r+1, last, r+1))
	sh.Heights[r] = 21
	r = sh.Add(WCell{Text: "Дата проверки: " + res.At.Format("02.01.2006 15:04") + "     Проверено юридических лиц: " + fmt.Sprint(len(res.Orgs)), Style: StWrap})
	sh.Merges = append(sh.Merges, fmt.Sprintf("A%d:%s%d", r+1, last, r+1))
	sh.Add()
	header := []WCell{{Text: "№", Style: StHeader}, {Text: "Название", Style: StHeader}, {Text: "ИНН", Style: StHeader},
		{Text: "ОГРН", Style: StHeader}, {Text: "Адрес", Style: StHeader}}
	sh.Heights[sh.Add(append(header, listHeaders(res.Lists)...)...)] = 120
	for i, or := range res.Orgs {
		row := []WCell{{Text: fmt.Sprint(i + 1), Style: StCell}, {Text: or.Org.Name, Style: StCell}, {Text: or.Org.INN, Style: StCell},
			{Text: or.Org.OGRN, Style: StCell}, {Text: addrTexts(or.Org.Addrs), Style: StCell}}
		for _, l := range res.Lists {
			c := cellFor(or.Hits, l)
			if l.Err == nil && l.OrgErr != nil {
				note := "НЕ ПРОВЕРЕНО: юрлица перечня не прочитаны"
				if c.Style != StOK {
					note = c.Text + "\n" + note
				} else {
					c.Style = StPossible
				}
				c.Text = note
			}
			row = append(row, c)
		}
		sh.Add(row...)
	}
	return sh
}

// hitsSheet — лист «Совпадения»: все найденные связи; nil, если их нет.
func hitsSheet(res *CheckResult) *WSheet {
	sh := &WSheet{Name: "Совпадения", Widths: []float64{9, 7, 32, 13, 32, 22, 16, 38, 38, 18, 34}, Heights: map[int]float64{}}
	sh.Add(WCell{Text: "Найденные связи с перечнями", Style: StTitle})
	sh.Add()
	var hdr []WCell
	for _, t := range []string{"Тип", "№", "Клиент", "ДР / ИНН", "Адрес клиента", "Перечень", "№ в перечне", "Лицо в перечне", "Адрес в перечне", "Результат", "Признаки"} {
		hdr = append(hdr, WCell{Text: t, Style: StHeader})
	}
	sh.Heights[sh.Add(hdr...)] = 30
	n := 0
	add := func(kind string, num int, name, ident string, addrs []Address, hits []Hit) {
		for _, h := range hits {
			n++
			lvl, st := levelName(h.Level)
			var row []WCell
			for _, t := range []string{kind, fmt.Sprint(num), name, ident, addrTexts(addrs), h.List.Short + " от " + h.List.Date,
				h.id(), h.who(), addrTexts(h.addrs()), lvl, strings.Join(h.Why, ", ")} {
				row = append(row, WCell{Text: t, Style: StCell})
			}
			row[9].Style = st
			sh.Add(row...)
		}
	}
	for i, r := range res.Results {
		add("физлицо", i+1, r.Customer.FullName(), ruDate(r.Customer.DOB), r.Customer.Addrs, r.Hits)
	}
	for i, r := range res.Orgs {
		add("юрлицо", i+1, r.Org.Title(), r.Org.INN, r.Org.Addrs, r.Hits)
	}
	if n == 0 {
		return nil
	}
	return sh
}

// BuildReport собирает xlsx-отчёт.
func BuildReport(res *CheckResult) ([]byte, error) {
	main := &WSheet{Name: "Результаты проверки", Heights: map[int]float64{}}
	ncols := 5 + len(res.Lists)
	main.Widths = []float64{5, 34, 15, 13, 32}
	for range res.Lists {
		main.Widths = append(main.Widths, 38)
	}
	last := colName(ncols - 1)

	r := main.Add(WCell{Text: "Отчёт о проверке клиентов по перечням Росфинмониторинга", Style: StTitle})
	main.Merges = append(main.Merges, fmt.Sprintf("A%d:%s%d", r+1, last, r+1))
	main.Heights[r] = 21
	r = main.Add(WCell{Text: "Дата проверки: " + res.At.Format("02.01.2006 15:04") +
		"     Список клиентов: " + filepath.Base(res.ClientsFile) + "     Физических лиц: " + fmt.Sprint(len(res.Results)) + "     Юридических лиц: " + fmt.Sprint(len(res.Orgs)), Style: StWrap})
	main.Merges = append(main.Merges, fmt.Sprintf("A%d:%s%d", r+1, last, r+1))
	main.Add()

	header := []WCell{{Text: "№", Style: StHeader}, {Text: "ФИО", Style: StHeader}, {Text: "ИНН", Style: StHeader},
		{Text: "Дата рождения", Style: StHeader}, {Text: "Адрес", Style: StHeader}}
	hr := main.Add(append(header, listHeaders(res.Lists)...)...)
	main.Heights[hr] = 120

	for i, cr := range res.Results {
		c := cr.Customer
		row := []WCell{
			{Text: fmt.Sprint(i + 1), Style: StCell},
			{Text: c.FullName(), Style: StCell},
			{Text: c.INN, Style: StCell},
			{Text: ruDate(c.DOB), Style: StCell},
			{Text: addrTexts(c.Addrs), Style: StCell},
		}
		for _, l := range res.Lists {
			row = append(row, cellFor(cr.Hits, l))
		}
		main.Add(row...)
	}
	main.Add()

	var concl strings.Builder
	concl.WriteString(fmt.Sprintf("Заключение. Проверено физических лиц: %d, юридических лиц: %d. ", len(res.Results), len(res.Orgs)))
	switch {
	case res.Matches > 0:
		concl.WriteString(fmt.Sprintf("ВЫЯВЛЕНЫ СОВПАДЕНИЯ: %d клиент(а/ов) — см. красные ячейки и лист «Совпадения». ", res.Matches))
	case res.Possible > 0:
		concl.WriteString("Полных совпадений не выявлено. ")
	default:
		concl.WriteString("Совпадений не выявлено. ")
	}
	if res.Possible > 0 {
		concl.WriteString(fmt.Sprintf("Требуют ручной проверки: %d клиент(а/ов) — см. жёлтые ячейки. ", res.Possible))
	}
	if res.Warnings > 0 {
		concl.WriteString(fmt.Sprintf("Предупреждения (совпал адрес): %d клиент(а/ов) — см. оранжевые ячейки. ", res.Warnings))
	}
	concl.WriteString("Физические лица сверены по ФИО (включая другие имена из перечня), дате рождения, ИНН, СНИЛС, серии/номеру паспорта и адресу; юридические — по названию, ИНН, ОГРН и адресу.")
	for _, l := range res.Lists {
		if l.Err != nil {
			concl.WriteString(" ВНИМАНИЕ: " + l.Short + " не проверен — " + l.Err.Error() + ".")
		} else if l.OrgErr != nil {
			concl.WriteString(" ВНИМАНИЕ: юридические лица не проверены по списку «" + l.Short + "» — " + l.OrgErr.Error() + ".")
		}
	}
	severe := 0
	for _, is := range res.Issues {
		if is.Severe {
			severe++
		}
	}
	if severe > 0 {
		concl.WriteString(fmt.Sprintf(" К списку клиентов есть существенные замечания (%d) — см. лист «Замечания к списку».", severe))
	}
	cr := main.Add(WCell{Text: concl.String(), Style: StBold})
	main.Merges = append(main.Merges, fmt.Sprintf("A%d:%s%d", cr+1, last, cr+1))
	main.Heights[cr] = 90

	main.Add()
	for _, l := range res.Lists {
		src := "не найден"
		if l.File != "" {
			src = l.File
			if rel, err := filepath.Rel(res.OutputDir, l.File); err == nil && !strings.HasPrefix(rel, "..") {
				src = "downloads/" + filepath.ToSlash(rel)
			}
		}
		rr := main.Add(WCell{Text: l.Short + (func() string {
			if l.Date != "" {
				return " от " + l.Date
			}
			return ""
		}()) + ": " + src, Style: StWrap})
		main.Merges = append(main.Merges, fmt.Sprintf("A%d:%s%d", rr+1, last, rr+1))
	}

	sheets := []*WSheet{main}

	if len(res.Orgs) > 0 {
		sheets = append(sheets, orgSheet(res))
	}
	if h := hitsSheet(res); h != nil {
		sheets = append(sheets, h)
	}

	// Лист замечаний.
	if len(res.Issues) > 0 {
		is := &WSheet{Name: "Замечания к списку", Widths: []float64{12, 9, 32, 15, 45, 50, 14}, Heights: map[int]float64{}}
		is.Add(WCell{Text: "Замечания к файлу «" + filepath.Base(res.ClientsFile) + "»", Style: StTitle})
		is.Add(WCell{Text: "Существенные замечания влияют на точность проверки — их нужно исправить в файле. Остальные — к сведению или уже исправлены автоматически.", Style: StWrap})
		is.Merges = append(is.Merges, "A2:G2")
		is.Add()
		hr := is.Add(WCell{Text: "Лист", Style: StHeader}, WCell{Text: "Строка в файле", Style: StHeader}, WCell{Text: "Клиент", Style: StHeader},
			WCell{Text: "Поле", Style: StHeader}, WCell{Text: "Замечание", Style: StHeader},
			WCell{Text: "Что сделано / последствия", Style: StHeader}, WCell{Text: "Важность", Style: StHeader})
		is.Heights[hr] = 30
		sorted := append([]Issue(nil), res.Issues...)
		sort.SliceStable(sorted, func(a, b int) bool {
			if sorted[a].Severe != sorted[b].Severe {
				return sorted[a].Severe
			}
			if sorted[a].Sheet != sorted[b].Sheet {
				return false // порядок листов — как в файле
			}
			return sorted[a].Row < sorted[b].Row
		})
		for _, x := range sorted {
			imp, st := "к сведению", StCell
			if x.Severe {
				imp, st = "существенное", StPossible
			}
			is.Add(WCell{Text: x.Sheet, Style: StCell}, WCell{Text: fmt.Sprint(x.Row), Style: StCell}, WCell{Text: x.Customer, Style: StCell},
				WCell{Text: x.Field, Style: StCell}, WCell{Text: x.Problem, Style: StCell},
				WCell{Text: x.Action, Style: StCell}, WCell{Text: imp, Style: st})
		}
		sheets = append(sheets, is)
	}

	return WriteWorkbook(sheets)
}

// orgListErr: хотя бы в одном перечне не прочитались юрлица.
func (res *CheckResult) orgListErr() bool {
	for _, l := range res.Lists {
		if l.OrgErr != nil {
			return true
		}
	}
	return false
}

// checkMail — тема и текст письма по итогам проверки.
func checkMail(res *CheckResult) (string, string) {
	var subject string
	switch {
	case res.Matches > 0:
		subject = fmt.Sprintf("ВНИМАНИЕ! rosfin: СОВПАДЕНИЕ при проверке клиентов (%d)", res.Matches)
	case res.Possible > 0:
		subject = fmt.Sprintf("rosfin: проверка клиентов — требуется ручная проверка (%d)", res.Possible)
	case res.orgListErr() && len(res.Orgs) > 0:
		subject = "rosfin: проверка клиентов — юрлица проверены НЕ ПОЛНОСТЬЮ"
	case res.Warnings > 0:
		subject = fmt.Sprintf("rosfin: проверка клиентов — предупреждения: совпал адрес (%d)", res.Warnings)
	default:
		subject = "rosfin: проверка клиентов — совпадений нет"
	}
	var b strings.Builder
	b.WriteString("Проверка клиентов по перечням Росфинмониторинга\r\n")
	b.WriteString("Дата: " + res.At.Format("02.01.2006 15:04") + "\r\n")
	b.WriteString("Список: " + res.ClientsFile + "\r\n")
	b.WriteString("Отчёт: " + res.ReportPath + "\r\n\r\n")
	b.WriteString("Перечни:\r\n")
	for _, l := range res.Lists {
		if l.Err != nil {
			b.WriteString("  " + l.Short + ": НЕ ПРОВЕРЕН — " + l.Err.Error() + "\r\n")
		} else {
			b.WriteString(fmt.Sprintf("  %s от %s (физлиц: %d, юрлиц: %d)\r\n", l.Short, l.Date, len(l.Persons), len(l.Orgs)))
			if l.OrgErr != nil {
				b.WriteString("    ВНИМАНИЕ: юридические лица по этому перечню НЕ ПРОВЕРЕНЫ — " + l.OrgErr.Error() + "\r\n")
			}
		}
	}
	b.WriteString(fmt.Sprintf("\r\nПроверено физических лиц: %d\r\nПроверено юридических лиц: %d\r\nСовпадений: %d\r\nТребуют ручной проверки: %d\r\nПредупреждений: %d\r\n",
		len(res.Results), len(res.Orgs), res.Matches, res.Possible, res.Warnings))
	if res.Matches+res.Possible+res.Warnings > 0 {
		b.WriteString("\r\nПодробности:\r\n")
		add := func(kind string, n int, name string, hits []Hit) {
			for _, h := range hits {
				if h.Level < LevelWarning {
					continue
				}
				lvl, _ := levelName(h.Level)
				b.WriteString(fmt.Sprintf("  %s %d. %s — %s, %s: %s\r\n", kind, n, name, lvl, h.List.Short, hitText(h)))
			}
		}
		for i, r := range res.Results {
			add("Физлицо", i+1, r.Customer.FullName(), r.Hits)
		}
		for i, r := range res.Orgs {
			add("Юрлицо", i+1, r.Org.Title(), r.Hits)
		}
	}
	severe := 0
	for _, is := range res.Issues {
		if is.Severe {
			severe++
		}
	}
	if len(res.Issues) > 0 {
		b.WriteString(fmt.Sprintf("\r\nЗамечания к списку клиентов: %d (существенных: %d) — лист «Замечания к списку» в отчёте.\r\n", len(res.Issues), severe))
	}
	return subject, b.String()
}
