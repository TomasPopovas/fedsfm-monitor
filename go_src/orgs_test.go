package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

const testOrgXML = `<?xml version="1.0" encoding="UTF-8"?>
<Перечень><ДатаПеречня>2026-12-20</ДатаПеречня><АктуальныйПеречень>
<Субъект><ИдСубъекта>1</ИдСубъекта><ТипСубъекта><Идентификатор>3</Идентификатор><Наименование>Юридическое лицо, включенное в Перечень</Наименование></ТипСубъекта><Орг><Наименование>ОБЩЕСТВО С ОГРАНИЧЕННОЙ ОТВЕТСТВЕННОСТЬЮ "РОМАШКА"</Наименование><НаименованиеЛат>ROMASHKA</НаименованиеЛат><ИНН>0000001011</ИНН><ОГРН>1000000000000</ОГРН>
 <СписокДрНаименований><ДрНаименование><Наименование>ООО "ЛЮТИК"</Наименование></ДрНаименование></СписокДрНаименований></Орг>
 <СписокАдресов><Адрес><ТипАдреса><Идентификатор>1</Идентификатор><Наименование>Адрес места нахождения</Наименование></ТипАдреса><ТекстАдреса>РОССИЙСКАЯ ФЕДЕРАЦИЯ, Г. ТЕСТОГРАД, УЛ. ЛЕСНАЯ, Д. 1</ТекстАдреса><Страна><Наименование>РОССИЙСКАЯ ФЕДЕРАЦИЯ</Наименование></Страна></Адрес></СписокАдресов></Субъект>
<Субъект><ИдСубъекта>2</ИдСубъекта><Орг><Наименование>РЕЛИГИОЗНАЯ ГРУППА «СЕВЕРНЫЙ ВЕТЕР»</Наименование></Орг></Субъект>
<Субъект><ИдСубъекта>3</ИдСубъекта><ФЛ><ФИО>ПРИМЕРОВ ПЁТР ПЕТРОВИЧ</ФИО><Фамилия>ПРИМЕРОВ</Фамилия><ДатаРождения>1980-05-01</ДатаРождения><ИНН>500100732259</ИНН></ФЛ>
 <СписокАдресов><Адрес><ТекстАдреса>РОССИЙСКАЯ ФЕДЕРАЦИЯ, Г. ТЕСТОГРАД, УЛ. К. МАРКСА, Д. 78, КВ. 5</ТекстАдреса></Адрес></СписокАдресов></Субъект>
</АктуальныйПеречень></Перечень>`

func testOrgClient(name, inn, ogrn, addr string) OrgClient {
	o := OrgClient{Name: name, INN: inn, OGRN: ogrn, key: orgKey(name), quoted: quotedKeys(name)}
	if addr != "" {
		o.Addrs = []Address{ParseAddress(addr)}
	}
	o.person = orgAsPerson(o)
	return o
}

func TestMatchOrg(t *testing.T) {
	_, orgs, _, _, err := parseRosfinList([]byte(testOrgXML))
	if err != nil || len(orgs) != 2 {
		t.Fatalf("%v %+v", err, orgs)
	}
	if len(orgs[0].Names) != 3 || !strings.Contains(orgs[0].Display, "РОМАШКА") || len(orgs[0].Addrs) != 1 || orgs[0].OGRNs[0] != "1000000000000" {
		t.Fatalf("разбор: %+v", orgs[0])
	}
	cases := []struct {
		title string
		o     OrgClient
		p     int
		want  int
	}{
		{"только ИНН", testOrgClient("", "0000001011", "", ""), 0, LevelMatch},
		{"только ОГРН", testOrgClient("", "", "1000000000000", ""), 0, LevelMatch},
		{"только название", testOrgClient("Ромашка, ООО", "", "", ""), 0, LevelPossible},
		{"другое название из перечня", testOrgClient("ООО «Лютик»", "", "", ""), 0, LevelPossible},
		{"название и адрес", testOrgClient("ООО Ромашка", "", "", "Тестоград, ул Лесная, дом 1"), 0, LevelMatch},
		{"название то же, ИНН другой", testOrgClient("ООО «Ромашка»", "0000002022", "", ""), 0, LevelNamesake},
		{"только адрес", testOrgClient("", "", "", "г. Тестоград, ул. Лесная, д. 1, оф. 3"), 0, LevelWarning},
		{"посторонняя", testOrgClient("ООО «Василёк»", "0000002022", "", "г. Тестоград, ул. Лесная, д. 2"), 0, LevelNone},
		{"название в кавычках", testOrgClient("ООО «Северный ветер»", "", "", ""), 1, LevelPossible},
		{"пустое название", testOrgClient("ООО", "", "", ""), 1, LevelNone},
	}
	for _, c := range cases {
		if got, why := MatchOrg(c.o, orgs[c.p]); got != c.want {
			t.Errorf("%s: %d, want %d (%v)", c.title, got, c.want, why)
		}
	}
}

func TestPersonAddress(t *testing.T) {
	ps, _, _, _, _ := parseRosfinList([]byte(testOrgXML))
	l := &ListData{Key: "terrorism", Persons: ps}
	const same = "Тестоград, ул Карла Маркса, дом 78, кв 5"
	cases := []struct {
		title, surname, name, dob, addr string
		want                            int
	}{
		{"ДР и адрес, имя другое", "Другой", "Олег", "1980-05-01", same, LevelWarning},
		{"ДР и дом, квартира другая", "Другой", "Олег", "1980-05-01", "Тестоград, ул Маркса К., д. 78, кв. 9", LevelWarning},
		{"весь адрес, ДР другая", "Другой", "Олег", "1970-01-01", same, LevelWarning},
		{"только дом, ДР другая", "Другой", "Олег", "1970-01-01", "г. Тестоград, ул. Карла Маркса, д. 78, кв. 9", LevelNone},
		{"только ДР", "Другой", "Олег", "1980-05-01", "г. Тестоград, ул. Лесная, д. 1", LevelNone},
		{"только ДР, адреса нет", "Другой", "Олег", "1980-05-01", "", LevelNone},
		{"тёзка с другой ДР в том же доме", "Примеров", "Пётр", "1970-01-01", "г. Тестоград, ул. Карла Маркса, д. 78, кв. 9", LevelWarning},
	}
	for _, c := range cases {
		cl := cust(c.surname, c.name, "", c.dob, "", "", "")
		if c.addr != "" {
			cl.Addrs = []Address{ParseAddress(c.addr)}
		}
		res := RunMatching([]Customer{cl}, []*ListData{l})
		if got := res[0].Level(""); got != c.want {
			t.Errorf("%s: %d, want %d (%+v)", c.title, got, c.want, res[0].Hits)
		}
	}
}

func TestValidOrgIDs(t *testing.T) {
	if !validINN10("0000001011") || validINN10("0000001012") {
		t.Fatal("ИНН юрлица")
	}
	if !validOGRN("1000000000000") || validOGRN("1000000000001") {
		t.Fatal("ОГРН")
	}
}

// testBook собирает книгу из нескольких листов (строки — inlineStr).
func testBook(t *testing.T, names []string, sheets [][][]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, content string) {
		w, _ := zw.Create(name)
		_, _ = io.WriteString(w, content)
	}
	var wb, rels strings.Builder
	for i, rows := range sheets {
		fmt.Fprintf(&wb, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, names[i], i+1, i+1)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Target="worksheets/sheet%d.xml"/>`, i+1, i+1)
		var sh strings.Builder
		for r, row := range rows {
			fmt.Fprintf(&sh, `<row r="%d">`, r+1)
			for c, v := range row {
				if v != "" {
					fmt.Fprintf(&sh, `<c r="%s%d" t="inlineStr"><is><t>%s</t></is></c>`, colName(c), r+1, xmlEscape(v))
				}
			}
			sh.WriteString(`</row>`)
		}
		add(fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), `<worksheet><sheetData>`+sh.String()+`</sheetData></worksheet>`)
	}
	add("xl/workbook.xml", `<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>`+wb.String()+`</sheets></workbook>`)
	add("xl/_rels/workbook.xml.rels", `<Relationships>`+rels.String()+`</Relationships>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOrgsEndToEnd(t *testing.T) {
	cfg := setupCheckDir(t, nil)
	latest := cfg.OutputDir + "/2026-10-23_17-45/terrorism/23.10.2026-v 2.2.xml"
	if err := os.WriteFile(latest, []byte(testOrgXML), 0o644); err != nil {
		t.Fatal(err)
	}
	book := testBook(t, []string{"ФЛ", "ЮЛ", "Заметки"}, [][][]string{
		{{"Фамилия", "Имя", "Отчество", "Дата рождения", "Адрес"},
			{"Другой", "Олег", "Олегович", "01.05.1980", "Тестоград, ул Карла Маркса, 78, 5"},
			{"Чистый", "Олег", "Олегович", "01.05.1981", ""}},
		{{"ИНН", "ОГРН", "Наименование", "Адрес"},
			{"0000001011"},
			{},
			{"", "", "Северный ветер"},
			{"", "", "", "Г. ТЕСТОГРАД, УЛ. ЛЕСНАЯ, Д. 1"},
			{"500100732259", "", "ИП Примеров Пётр Петрович"},
			{"0000002022", "", "ООО Василёк"}},
		{{"просто текст"}},
	})
	if err := os.WriteFile(cfg.CheckFile, book, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := CheckClients(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Results) != 2 || len(res.Orgs) != 5 || res.Matches != 2 || res.Possible != 1 || res.Warnings != 2 {
		t.Fatalf("физлиц %d, юрлиц %d, совпадений %d, проверить %d, предупреждений %d",
			len(res.Results), len(res.Orgs), res.Matches, res.Possible, res.Warnings)
	}
	report, err := os.ReadFile(res.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	sheets, err := ReadSheets(report)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range sheets {
		names = append(names, s.Name)
	}
	if got := strings.Join(names, ","); got != "Результаты проверки,Юридические лица,Совпадения,Замечания к списку" {
		t.Fatalf("листы отчёта: %s", got)
	}
	unread := false
	for _, is := range res.Issues {
		unread = unread || (is.Sheet == "Заметки" && is.Severe)
	}
	if !unread {
		t.Error("нет замечания о непроверенном листе")
	}
	subject, body := checkMail(res)
	if !strings.HasPrefix(subject, "ВНИМАНИЕ!") || !strings.Contains(body, "Юрлицо 1. ИНН 0000001011 — СОВПАДЕНИЕ") || !strings.Contains(body, "предупреждение") {
		t.Errorf("письмо: %s\n%s", subject, body)
	}
}

// Если организации перечня не читаются, отчёт и письмо обязаны это сказать.
func TestUnreadOrgsAreReported(t *testing.T) {
	cfg := setupCheckDir(t, nil)
	latest := cfg.OutputDir + "/2026-10-23_17-45/terrorism/23.10.2026-v 2.2.xml"
	bad := strings.NewReplacer("<Орг>", "<Новое>", "</Орг>", "</Новое>").Replace(testOrgXML)
	if err := os.WriteFile(latest, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	book := testBook(t, []string{"ЮЛ"}, [][][]string{{{"ИНН", "ОГРН", "Наименование"}, {"0000002022", "", "ООО Василёк"}}})
	if err := os.WriteFile(cfg.CheckFile, book, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := CheckClients(cfg)
	if err != nil {
		t.Fatal(err)
	}
	subject, body := checkMail(res)
	if !strings.Contains(subject, "НЕ ПОЛНОСТЬЮ") || !strings.Contains(body, "НЕ ПРОВЕРЕНЫ") {
		t.Errorf("письмо молчит: %s\n%s", subject, body)
	}
	if c := orgSheet(res).Rows[4][5]; !strings.HasPrefix(c.Text, "НЕ ПРОВЕРЕНО") {
		t.Errorf("ячейка: %+v", c)
	}
}
