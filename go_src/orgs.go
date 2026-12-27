package main

// Юридические лица из списка на проверку: чтение листа и сверка с перечнями.
//
// Уровни результата:
//   СОВПАДЕНИЕ        — совпал ИНН или ОГРН; либо название и адрес.
//   ТРЕБУЕТ ПРОВЕРКИ  — совпало только название, а ИНН и ОГРН сравнить нельзя
//                       (в перечне их часто нет).
//   ПРЕДУПРЕЖДЕНИЕ    — название другое, но совпал адрес.
//   для сведения      — название то же, но ИНН или ОГРН другие.
//
// ИП на этом листе (ИНН из 12 цифр или «ИП» в названии) дополнительно
// сверяется с физическими лицами из перечней.

import (
	"fmt"
	"regexp"
	"strings"
)

// OrgClient — организация из списка.
type OrgClient struct {
	Sheet string
	Row   int
	Name  string
	INN   string
	OGRN  string
	Addrs []Address

	key    string    // название без формы собственности, кавычек и пробелов
	quoted []string  // части названия в кавычках
	person *Customer // для ИП: сверка с физлицами
}

// OrgResult — итог по одной организации.
type OrgResult struct {
	Org  OrgClient
	Hits []Hit
}

func (r OrgResult) Level(key string) int { return hitsLevel(r.Hits, key) }

// ---------- название ----------

// Формы собственности: длинные раньше коротких.
var orgForms = []string{
	"ОБЩЕСТВО С ОГРАНИЧЕННОЙ ОТВЕТСТВЕННОСТЬЮ", "НЕПУБЛИЧНОЕ АКЦИОНЕРНОЕ ОБЩЕСТВО", "ПУБЛИЧНОЕ АКЦИОНЕРНОЕ ОБЩЕСТВО",
	"ЗАКРЫТОЕ АКЦИОНЕРНОЕ ОБЩЕСТВО", "ОТКРЫТОЕ АКЦИОНЕРНОЕ ОБЩЕСТВО", "АКЦИОНЕРНОЕ ОБЩЕСТВО",
	"АВТОНОМНАЯ НЕКОММЕРЧЕСКАЯ ОРГАНИЗАЦИЯ", "НЕКОММЕРЧЕСКАЯ ОРГАНИЗАЦИЯ", "ИНДИВИДУАЛЬНЫЙ ПРЕДПРИНИМАТЕЛЬ",
	"ООО", "ОАО", "ЗАО", "ПАО", "НАО", "АНО", "НКО", "ТОО", "АО", "ИП", "OOO", "OAO", "AO", "LLC", "LTD", "INC",
}

var reIP = regexp.MustCompile(`^(ИП|ИНДИВИДУАЛЬНЫЙ ПРЕДПРИНИМАТЕЛЬ) `)

func stripForm(n string) string {
	for changed := true; changed; {
		changed = false
		for _, f := range orgForms {
			if t := strings.TrimSuffix(strings.TrimPrefix(n+" ", f+" "), " "); t != n && t != "" {
				n, changed = strings.TrimSpace(t), true
			}
			if t := strings.TrimSuffix(n, " "+f); t != n && t != "" {
				n, changed = strings.TrimSpace(t), true
			}
		}
	}
	return n
}

// orgKey: «ООО "Рос-Маш"» и «РосМаш, ООО» дают один ключ.
func orgKey(raw string) string {
	return strings.ReplaceAll(stripForm(normName(raw)), " ", "")
}

func isQuote(r rune) bool { return strings.ContainsRune("\"«»“”„‟", r) }

// quotedKeys возвращает ключи частей названия, стоящих в кавычках.
func quotedKeys(raw string) []string {
	first, last := strings.IndexFunc(raw, isQuote), strings.LastIndexFunc(raw, isQuote)
	if first < 0 || first == last {
		return nil
	}
	inner := raw[first:last]
	var out []string
	for _, part := range append([]string{inner}, strings.FieldsFunc(inner, isQuote)...) {
		if k := orgKey(part); len([]rune(k)) >= 3 {
			addUnique(&out, k)
		}
	}
	return out
}

// ---------- чтение листа ----------

// orgHeader ищет в строке колонки листа юрлиц; ok — строка похожа на заголовок.
func orgHeader(row map[int]XCell) (map[string][]int, bool) {
	cols := map[string][]int{}
	for _, c := range sortedCols(row) {
		h := normHeader(row[c].Text)
		words := strings.Fields(h)
		switch {
		case isAddressHeader(h):
			cols["address"] = append(cols["address"], c)
		case strings.Contains(h, "огрн"):
			cols["ogrn"] = append(cols["ogrn"], c)
		case contains(words, "инн"):
			cols["inn"] = append(cols["inn"], c)
		case strings.HasPrefix(h, "назван"), strings.Contains(h, "наименован"),
			h == "организация", h == "юридическое лицо", h == "юрлицо", h == "компания", h == "контрагент":
			cols["name"] = append(cols["name"], c)
		}
	}
	found := 0
	for _, k := range []string{"name", "inn", "ogrn"} {
		if len(cols[k]) > 0 {
			found++
		}
	}
	return cols, found >= 2 || (len(cols["name"]) > 0 && len(cols["address"]) > 0)
}

// readOrgSheet читает лист юрлиц; ok=false — на листе нет нужных заголовков.
func readOrgSheet(sheet *XSheet) (orgs []OrgClient, issues []Issue, ok bool) {
	headerRow := 0
	var cols map[string][]int
	for _, r := range sortedKeys(sheet.Rows) {
		if r > maxHeaderRow {
			break
		}
		if found, is := orgHeader(sheet.Rows[r]); is {
			headerRow, cols = r, found
			break
		}
	}
	if headerRow == 0 {
		return nil, nil, false
	}
	get := func(row int, key string) XCell { // первая непустая из подходящих колонок
		for _, c := range cols[key] {
			if cell := sheet.Cell(row, c); strings.TrimSpace(cell.Text) != "" {
				return cell
			}
		}
		return XCell{}
	}

	seen := map[string]int{}
	for _, r := range sortedKeys(sheet.Rows) {
		if r <= headerRow {
			continue
		}
		o := OrgClient{Sheet: sheet.Name, Row: r, Name: strings.Join(strings.Fields(get(r, "name").Text), " ")}
		var iss []Issue
		add := func(field, problem, action string, severe bool) {
			iss = append(iss, Issue{Row: r, Field: field, Problem: problem, Action: action, Severe: severe})
		}

		innCell := get(r, "inn")
		o.INN, iss = idField(r, innCell, "ИНН", orgIDLen(innCell, 10, 12), iss)
		switch {
		case o.INN == "":
			add("ИНН", "не заполнен", "сверка по ИНН не выполнялась", false)
		case len(o.INN) == 10 && !validINN10(o.INN), len(o.INN) == 12 && !validINN12(o.INN):
			add("ИНН", "не сходится контрольная сумма — вероятна опечатка", "сверка по ИНН выполнена как есть", true)
		case len(o.INN) != 10 && len(o.INN) != 12:
			add("ИНН", fmt.Sprintf("%d цифр вместо 10 (у ИП — 12)", len(o.INN)), "сверка по ИНН выполнена как есть", true)
		}

		ogrnCell := get(r, "ogrn")
		if o.OGRN = digitsOnly(ogrnCell.Text); o.OGRN == "" {
			add("ОГРН", "не заполнен", "сверка по ОГРН не выполнялась", false)
		} else if len(o.OGRN) != 13 && len(o.OGRN) != 15 {
			add("ОГРН", fmt.Sprintf("%d цифр вместо 13 (у ИП — 15)", len(o.OGRN)), "сверка по ОГРН выполнена как есть", true)
		} else if !validOGRN(o.OGRN) {
			add("ОГРН", "не сходится контрольная цифра — вероятна опечатка", "сверка по ОГРН выполнена как есть", true)
		}

		o.Addrs = readAddrs(sheet, r, cols["address"])
		if o.Name == "" && o.INN == "" && o.OGRN == "" && len(o.Addrs) == 0 {
			continue // пустая строка
		}
		if o.Name == "" {
			add("Название", "не заполнено", "проверка по названию невозможна", o.INN == "" && o.OGRN == "")
		}
		iss = append(iss, addrIssues(r, o.Addrs)...)

		o.key, o.quoted = orgKey(o.Name), quotedKeys(o.Name)
		o.person = orgAsPerson(o)
		id := o.key + "|" + o.INN + "|" + o.OGRN
		if first, dup := seen[id]; dup {
			add("строка", fmt.Sprintf("организация повторяется (уже есть в строке %d)", first), "проверена дважды, на результат не влияет", false)
		} else {
			seen[id] = r
		}
		for i := range iss {
			iss[i].Customer, iss[i].Sheet = o.Title(), sheet.Name
		}
		orgs, issues = append(orgs, o), append(issues, iss...)
	}
	for _, need := range []struct{ key, title string }{
		{"name", "Название"}, {"inn", "ИНН"}, {"ogrn", "ОГРН"}, {"address", "Адрес"},
	} {
		if len(cols[need.key]) == 0 {
			issues = append(issues, Issue{Sheet: sheet.Name, Row: headerRow, Field: need.title,
				Problem: "на листе нет колонки «" + need.title + "»", Action: "проверка по этому полю не выполнялась", Severe: true})
		}
	}
	return orgs, issues, true
}

// Title — название для отчёта; если его нет — ИНН или ОГРН.
func (o OrgClient) Title() string {
	switch {
	case o.Name != "":
		return o.Name
	case o.INN != "":
		return "ИНН " + o.INN
	case o.OGRN != "":
		return "ОГРН " + o.OGRN
	}
	return "(без названия)"
}

// orgIDLen: какой длины ждать ИНН, записанный числом (без ведущих нулей).
func orgIDLen(cell XCell, org, ip int) int {
	if len(digitsOnly(cell.Text)) > org {
		return ip
	}
	return org
}

// orgAsPerson: у ИП в названии стоит ФИО — его сверяем и с физлицами.
func orgAsPerson(o OrgClient) *Customer {
	name := normName(o.Name)
	ip := reIP.MatchString(name + " ")
	if !ip && len(o.INN) != 12 {
		return nil
	}
	c := &Customer{Row: o.Row, Addrs: o.Addrs}
	if len(o.INN) == 12 {
		c.INN = o.INN
	}
	if f := strings.Fields(stripForm(name)); ip && len(f) >= 2 {
		c.Surname, c.Name, c.Patronymic = f[0], f[1], strings.Join(f[2:], " ")
		c.normSurname, c.normName, c.normFull = normName(c.Surname), normName(c.Name), normName(c.FullName())
	}
	return c
}

func validINN10(inn string) bool {
	if len(inn) != 10 || !isAllDigits(inn) {
		return false
	}
	s := 0
	for i, w := range []int{2, 4, 10, 3, 5, 9, 4, 6, 8} {
		s += w * int(inn[i]-'0')
	}
	return s%11%10 == int(inn[9]-'0')
}

// validOGRN — контрольная цифра ОГРН (13 цифр) и ОГРНИП (15 цифр).
func validOGRN(s string) bool {
	if !isAllDigits(s) || (len(s) != 13 && len(s) != 15) {
		return false
	}
	mod, rem := len(s)-2, 0
	for i := 0; i < len(s)-1; i++ {
		rem = (rem*10 + int(s[i]-'0')) % mod
	}
	return rem%10 == int(s[len(s)-1]-'0')
}

// ---------- сопоставление ----------

// MatchOrg сверяет организацию с одной организацией из перечня.
func MatchOrg(o OrgClient, p ListOrg) (int, []string) {
	var why []string
	strong := false
	if o.INN != "" && contains(p.INNs, o.INN) {
		why, strong = append(why, "ИНН"), true
	}
	if o.OGRN != "" && contains(p.OGRNs, o.OGRN) {
		why, strong = append(why, "ОГРН"), true
	}
	idsDiffer := !strong && (o.INN != "" && len(p.INNs) > 0 || o.OGRN != "" && len(p.OGRNs) > 0)

	name := false
	if o.key != "" && contains(p.Names, o.key) {
		name = true
		why = append(why, "название")
	} else if (o.key != "" && contains(p.Quoted, o.key)) || shareWord(o.quoted, p.Names) || shareWord(o.quoted, p.Quoted) {
		name = true
		why = append(why, "название в кавычках")
	}

	addr, _ := bestAddr(o.Addrs, p.Addrs)
	if addr >= AddrHouse {
		why = append(why, addrWhy(addr))
	}

	switch {
	case strong:
		return LevelMatch, why
	case name && addr >= AddrHouse:
		return LevelMatch, why
	case name && idsDiffer:
		return LevelNamesake, append(why, "ИНН или ОГРН другие")
	case name:
		return LevelPossible, append(why, "ИНН и ОГРН сравнить нельзя")
	case addr >= AddrHouse:
		return LevelWarning, append(why, "название другое")
	}
	return LevelNone, nil
}
