package main

// Сравнение адресов.
//
// Адрес в перечнях и в списке клиентов — свободный текст, и пишут его
// по-разному: «Г. УСТЬ-ИЛИМСК, УЛ. К. МАРКСА, Д. 7» и «426000, Удмуртская Респ,
// г Усть-Илимск, ул Карла Маркса, дом 7». Поэтому строка раскладывается на
// части (регион, населённый пункт, улица, дом, квартира), и сравниваются части.
//
// Правило осторожное: если населённый пункт, улица или дом определить не
// удалось, совпадением это не считается.

import (
	"regexp"
	"strings"
	"unicode"
)

// Address — разобранный адрес.
type Address struct {
	Raw     string
	Region  []string   // слова региона: УДМУРТСКАЯ
	Place   []string   // слова населённого пункта: УСТЬ, ИЛИМСК
	Streets [][]string // улица, микрорайон, квартал: слова каждого
	House   string     // 7, 5А, 5/12
	Corp    string     // корпус и строение: К2С1
	Flat    string     // квартира, офис, помещение
}

// Насколько совпали два адреса.
const (
	AddrNone   = 0
	AddrStreet = 1 // населённый пункт и улица; номер дома хотя бы в одном адресе не указан
	AddrHouse  = 2 // дом тот же; квартира другая или указана только с одной стороны
	AddrFull   = 3 // совпало всё, включая квартиру (или её нет в обоих адресах)
)

type addrKind int

const (
	akNone addrKind = iota
	akRegion
	akDistrict // район, округ: в сравнении не участвует
	akPlace
	akStreet
	akHouse
	akCorp
	akBuilding
	akFlat
	akSkip // этаж и подобное
)

var addrMarkers = map[string]addrKind{
	"РЕСП": akRegion, "РЕСПУБЛИКА": akRegion, "ОБЛ": akRegion, "ОБЛАСТЬ": akRegion, "КРАЙ": akRegion, "АО": akRegion,
	"Р-Н": akDistrict, "РН": akDistrict, "РАЙОН": akDistrict, "ОКРУГ": akDistrict, "ТЕР": akDistrict,
	"ВН": akDistrict, "МУНИЦИПАЛЬНЫЙ": akDistrict, "ГОРОДСКОЙ": akDistrict,
	"Г": akPlace, "ГОР": akPlace, "ГОРОД": akPlace, "С": akPlace, "СЕЛО": akPlace, "П": akPlace, "ПОС": akPlace,
	"ПОСЕЛОК": akPlace, "ПГТ": akPlace, "РП": akPlace, "ДЕР": akPlace, "ДЕРЕВНЯ": akPlace, "СТ-ЦА": akPlace,
	"СТАНИЦА": akPlace, "Х": akPlace, "ХУТОР": akPlace, "АУЛ": akPlace, "СЛОБОДА": akPlace,
	"УЛ": akStreet, "УЛИЦА": akStreet, "ПР": akStreet, "ПР-Т": akStreet, "ПР-КТ": akStreet, "ПРОСП": akStreet,
	"ПРОСПЕКТ": akStreet, "ПЕР": akStreet, "ПЕРЕУЛОК": akStreet, "Ш": akStreet, "ШОССЕ": akStreet, "НАБ": akStreet,
	"НАБЕРЕЖНАЯ": akStreet, "Б-Р": akStreet, "БУЛ": akStreet, "БУЛЬВАР": akStreet, "ПЛ": akStreet, "ПЛОЩАДЬ": akStreet,
	"ПР-Д": akStreet, "ПРОЕЗД": akStreet, "ТУП": akStreet, "ТУПИК": akStreet, "МКР": akStreet, "МКРН": akStreet, "МКР-Н": akStreet,
	"МИКРОРАЙОН": akStreet, "КВ-Л": akStreet, "КВАРТАЛ": akStreet, "АЛЛЕЯ": akStreet, "ТРАКТ": akStreet,
	"ДОМ": akHouse, "ВЛ": akHouse, "ВЛАД": akHouse, "ВЛАДЕНИЕ": akHouse, "ДОМОВЛАДЕНИЕ": akHouse, "ДВЛД": akHouse,
	"КОРП": akCorp, "КОР": akCorp, "КОРПУС": akCorp,
	"СТР": akBuilding, "СТРОЕНИЕ": akBuilding, "ЛИТ": akBuilding, "ЛИТЕР": akBuilding, "ЛИТЕРА": akBuilding,
	"КВАРТИРА": akFlat, "ОФ": akFlat, "ОФИС": akFlat, "ПОМ": akFlat, "ПОМЕЩ": akFlat, "ПОМЕЩЕНИЕ": akFlat,
	"КОМ": akFlat, "КОМН": akFlat, "КОМНАТА": akFlat,
	"ЭТ": akSkip, "ЭТАЖ": akSkip, "ПОДЪЕЗД": akSkip, "ПОД": akSkip,
}

var (
	reCountry  = regexp.MustCompile(`РОССИЙСКАЯ ФЕДЕРАЦИЯ|(^|[\s,])(РОССИЯ|РФ)([\s,]|$)`)
	reHouseExt = regexp.MustCompile(`^(\d+[А-Я]?(?:/\d+)?)(?:К(\d+))?(?:С(\d+))?$`)
	reHouseApt = regexp.MustCompile(`^(\d+[А-Я]?(?:/\d+)?)-(\d+[А-Я]?)$`)
	reOrdinal  = regexp.MustCompile(`^(\d+)-?(Я|Й|Ы?Й|А?Я|Е|О?Е)$`)
)

func startsDigit(s string) bool { return s != "" && s[0] >= '0' && s[0] <= '9' }

func isLetterWord(s string) bool {
	r := []rune(s)
	return len(r) == 1 && unicode.IsLetter(r[0])
}

// addrSegments делит адрес на части по запятым, а части — на слова.
func addrSegments(raw string) [][]string {
	s := strings.ReplaceAll(strings.ToUpper(raw), "Ё", "Е")
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '/', r == '-':
			return r
		case r == ',', r == ';', r == '\n':
			return ','
		case r == '–', r == '—', r == '‑':
			return '-'
		}
		return ' '
	}, s)
	s = reCountry.ReplaceAllString(s, ",")
	var out [][]string
	for _, seg := range strings.Split(s, ",") {
		var toks []string
		for _, w := range strings.Fields(seg) {
			w = strings.Trim(w, "-/")
			if w == "" {
				continue
			}
			if hasCyrillic(w) || startsDigit(w) {
				w = strings.Map(func(r rune) rune {
					if c, ok := latinToCyr[r]; ok {
						return c
					}
					return r
				}, w)
			}
			_, marker := addrMarkers[w]
			switch {
			case marker, startsDigit(w):
				toks = append(toks, w)
			default: // УСТЬ-ИЛИМСК и УСТЬ ИЛИМСК — одно и то же
				toks = append(toks, strings.FieldsFunc(w, func(r rune) bool { return r == '-' || r == '/' })...)
			}
		}
		if len(toks) > 0 {
			out = append(out, toks)
		}
	}
	return out
}

// ParseAddress раскладывает адрес на части.
func ParseAddress(raw string) Address {
	a := Address{Raw: strings.Join(strings.Fields(raw), " ")}
	var loose [][]string // слова без пометки «г.», «ул.»

	addStreet := func(w []string) {
		if len(w) > 0 {
			a.Streets = append(a.Streets, w)
		}
	}
	setHouse := func(tok string) {
		if a.House != "" {
			return
		}
		if m := reHouseApt.FindStringSubmatch(tok); m != nil { // «5-12» — дом 5, квартира 12
			a.House = m[1]
			if a.Flat == "" {
				a.Flat = m[2]
			}
			return
		}
		if m := reHouseExt.FindStringSubmatch(tok); m != nil && (m[2] != "" || m[3] != "") { // «5К2С1»
			a.House = m[1]
			if m[2] != "" {
				a.Corp += "К" + m[2]
			}
			if m[3] != "" {
				a.Corp += "С" + m[3]
			}
			return
		}
		a.House = tok
	}
	store := func(kind addrKind, words []string) {
		if len(words) == 0 {
			return
		}
		switch kind {
		case akRegion:
			a.Region = append(a.Region, words...)
		case akPlace:
			a.Place = append(a.Place, words...)
		case akStreet:
			addStreet(words)
		case akNone:
			loose = append(loose, words)
		}
	}

	for _, seg := range addrSegments(raw) {
		kind := akNone
		var words []string
		flush := func() { store(kind, words); kind, words = akNone, nil }
		kindAt := func(i int) addrKind {
			if i >= len(seg) {
				return akNone
			}
			next := ""
			if i+1 < len(seg) {
				next = seg[i+1]
			}
			switch seg[i] {
			case "Д":
				if startsDigit(next) {
					return akHouse
				}
				return akPlace
			case "К":
				if startsDigit(next) {
					return akCorp
				}
				return akNone // инициал: «К. МАРКСА»
			case "КВ":
				if startsDigit(next) {
					return akFlat
				}
				return akStreet
			case "СТ":
				if startsDigit(next) {
					return akBuilding
				}
				return akPlace
			case "С", "П", "Х", "Г", "АО":
				if next == "" && len(words) == 0 && i > 0 {
					return akNone
				}
			}
			return addrMarkers[seg[i]]
		}
		for i := 0; i < len(seg); i++ {
			tok := seg[i]
			k := kindAt(i)
			switch k {
			case akHouse, akCorp, akBuilding, akFlat, akSkip:
				flush()
				if i+1 >= len(seg) {
					continue
				}
				if !startsDigit(seg[i+1]) && !isLetterWord(seg[i+1]) {
					continue
				}
				i++
				val := seg[i]
				// «Д. 5 А» — литера отдельно от номера.
				if startsDigit(val) && i+1 < len(seg) && isLetterWord(seg[i+1]) && kindAt(i+1) == akNone &&
					(i+2 >= len(seg) || kindAt(i+2) != akNone) {
					i++
					val += seg[i]
				}
				switch k {
				case akHouse:
					setHouse(val)
				case akCorp:
					a.Corp += "К" + val
				case akBuilding:
					a.Corp += "С" + val
				case akFlat:
					if a.Flat == "" {
						a.Flat = val
					}
				}
				continue
			case akRegion, akDistrict, akPlace, akStreet:
				// Пометка после названия («УДМУРТСКАЯ РЕСП», «ЛЕНИНСКИЙ ПРОСПЕКТ»)
				// или перед ним («РЕСПУБЛИКА ТАТАРСТАН», «УЛ. ЛЕНИНА»).
				nextIsWord := i+1 < len(seg) && kindAt(i+1) == akNone && !startsDigit(seg[i+1])
				postfix := kind == akNone && len(words) > 0 &&
					(k == akRegion || k == akDistrict || !nextIsWord)
				if postfix {
					kind = k
					flush()
					continue
				}
				flush()
				kind = k
				continue
			}
			// Обычное слово или число.
			if startsDigit(tok) {
				if m := reOrdinal.FindStringSubmatch(tok); m != nil { // «1-Я СОВЕТСКАЯ»
					words = append(words, m[1])
					continue
				}
				nextIsWord := i+1 < len(seg) && kindAt(i+1) == akNone && !startsDigit(seg[i+1]) && !isLetterWord(seg[i+1])
				switch {
				case len([]rune(tok)) == 6 && isAllDigits(tok) && kind == akNone && len(words) == 0:
					// почтовый индекс
				case kind == akStreet && len(words) == 0, nextIsWord: // «МКР. 5», «УЛ. 8 МАРТА»
					words = append(words, tok)
				default:
					hadStreet := kind == akStreet || len(a.Streets) > 0
					if kind == akNone && len(words) > 0 { // «ЛЕНИНА 5»
						kind, hadStreet = akStreet, true
					}
					flush()
					if i+1 < len(seg) && isLetterWord(seg[i+1]) && kindAt(i+1) == akNone {
						i++
						tok += seg[i]
					}
					if a.House == "" && (hadStreet || len(a.Place) > 0 || len(loose) > 0) {
						setHouse(tok)
					} else if a.House != "" && a.Flat == "" {
						a.Flat = tok
					}
				}
				continue
			}
			if tok == "ИМ" || tok == "ИМЕНИ" {
				continue
			}
			words = append(words, tok)
		}
		flush()
	}

	// Слова без пометок: последнее перед домом — улица, если её ещё нет и
	// населённый пункт известен; остальное — населённый пункт.
	if len(a.Streets) == 0 && len(loose) > 0 && a.House != "" && (len(a.Place) > 0 || len(loose) > 1) {
		addStreet(loose[len(loose)-1])
		loose = loose[:len(loose)-1]
	}
	if len(a.Place) == 0 {
		for _, l := range loose {
			a.Place = append(a.Place, l...)
		}
	}
	a.Place = dropShort(a.Place)
	a.Region = dropShort(a.Region)
	return a
}

// dropShort убирает одиночные буквы (обрывки сокращений вроде «Г.О.»).
func dropShort(words []string) []string {
	var out []string
	for _, w := range words {
		if len([]rune(w)) > 1 {
			out = append(out, w)
		}
	}
	return out
}

// wordsMatch: все слова более короткого названия есть в более длинном;
// инициал совпадает со словом на ту же букву («К МАРКСА» = «КАРЛА МАРКСА»).
func wordsMatch(a, b []string) bool {
	if len(a) == len(b) {
		return wordsWithin(a, b) || wordsWithin(b, a)
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	return wordsWithin(a, b)
}

func wordsWithin(a, b []string) bool {
	used := make([]bool, len(b))
	full := false
	take := func(ok func(string) bool) bool {
		for i, w := range b {
			if !used[i] && ok(w) {
				used[i] = true
				return true
			}
		}
		return false
	}
	for _, w := range a {
		if isLetterWord(w) {
			continue
		}
		if !take(func(x string) bool { return x == w }) {
			return false
		}
		full = true
	}
	for _, w := range a {
		if isLetterWord(w) && !take(func(x string) bool { return strings.HasPrefix(x, w) }) {
			return false
		}
	}
	if !full {
		return false
	}
	// Лишний номер — это другая улица: «СОВЕТСКАЯ» и «2-Я СОВЕТСКАЯ».
	for i, w := range b {
		if !used[i] && startsDigit(w) {
			return false
		}
	}
	return true
}

func shareWord(a, b []string) bool {
	for _, w := range a {
		if contains(b, w) {
			return true
		}
	}
	return false
}

// CompareAddr сравнивает два адреса.
func CompareAddr(a, b Address) int {
	if len(a.Region) > 0 && len(b.Region) > 0 && !shareWord(a.Region, b.Region) {
		return AddrNone
	}
	if !wordsMatch(a.Place, b.Place) {
		return AddrNone
	}
	switch {
	case len(a.Streets) == 0 && len(b.Streets) == 0: // сёла без улиц: только дом
		if a.House == "" || b.House == "" {
			return AddrNone
		}
	default:
		same := false
		for _, x := range a.Streets {
			for _, y := range b.Streets {
				same = same || wordsMatch(x, y)
			}
		}
		if !same {
			return AddrNone
		}
		if a.House == "" || b.House == "" {
			return AddrStreet
		}
	}
	if a.House != b.House || (a.Corp != "" && b.Corp != "" && a.Corp != b.Corp) {
		return AddrNone
	}
	if a.Corp == b.Corp && a.Flat == b.Flat {
		return AddrFull
	}
	return AddrHouse
}

// bestAddr — лучшее совпадение среди всех пар адресов.
func bestAddr(mine, theirs []Address) (int, Address) {
	best, hit := AddrNone, Address{}
	for _, m := range mine {
		for _, t := range theirs {
			if l := CompareAddr(m, t); l > best {
				best, hit = l, t
			}
		}
	}
	return best, hit
}

func addrWhy(level int) string {
	switch level {
	case AddrFull:
		return "адрес"
	case AddrHouse:
		return "адрес до дома (квартира/помещение не совпадает или не указано)"
	case AddrStreet:
		return "населённый пункт и улица (номер дома не указан)"
	}
	return ""
}

func addrTexts(list []Address) string {
	var out []string
	for _, a := range list {
		addUnique(&out, a.Raw)
	}
	return strings.Join(out, "\n")
}

// indexKeys — ключи для быстрого поиска лиц с тем же домом.
func (a Address) indexKeys() []string {
	if a.House == "" {
		return nil
	}
	groups := a.Streets
	if len(groups) == 0 {
		groups = [][]string{a.Place}
	}
	var out []string
	for _, g := range groups {
		for _, w := range g {
			if !isLetterWord(w) {
				out = append(out, "a:"+w+"|"+a.House)
			}
		}
	}
	return out
}
