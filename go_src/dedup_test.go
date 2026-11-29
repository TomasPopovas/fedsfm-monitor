package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func zipOf(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(name)
	_, _ = io.WriteString(w, content)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// blindPortal — портал утра 27.11: вход и проверка сессии работают,
// полная лента событий отдаёт 504, XML перечня — 504, остальное отдаётся.
func blindPortal(t *testing.T, doc, mvk, oonRus, oonEng []byte) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/account/login", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	mux.HandleFunc("/EventNotifications/GetNotifications", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "isRead") { // проверка сессии при входе
			_, _ = w.Write([]byte(`{"data":{"notifications":[]}}`))
			return
		}
		w.WriteHeader(http.StatusGatewayTimeout)
	})
	file := func(name string, data []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
			_, _ = w.Write(data)
		}
	}
	mux.HandleFunc("/SkedDownload/GetActiveSked", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("type") == "doc" {
			file("perechen.zip", doc)(w, r)
			return
		}
		w.WriteHeader(http.StatusGatewayTimeout)
	})
	mux.HandleFunc("/XmlCatalogDownload/GetActiveMvk", file("mvk.xml", mvk))
	mux.HandleFunc("/XmlCatalogDownload/GetActiveOONRus", file("oon.xml", oonRus))
	mux.HandleFunc("/XmlCatalogDownload/GetActiveOONEng", file("oon.xml", oonEng))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func put(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// prevRuns раскладывает «прошлые» выгрузки, как на NAS.
func prevRuns(t *testing.T, doc, mvk, oonRus, oonEng []byte) string {
	base := t.TempDir()
	put(t, filepath.Join(base, "2026-09-19_08-41/mvk/perechen_mvk.xml"), mvk) // без manifest — хэш по файлу
	put(t, filepath.Join(base, "2026-11-26_09-35/oon/perechen_oon-rus.xml"), oonRus)
	put(t, filepath.Join(base, "2026-11-26_09-35/oon/perechen_oon-eng.xml"), oonEng)
	put(t, filepath.Join(base, "2026-11-26_17-50/terrorism/perechen_doc.zip"), doc)
	put(t, filepath.Join(base, "2026-11-26_17-50/terrorism/perechen_xml.zip"), []byte("xml"))
	m := Manifest{Files: []SavedFile{{Archive: "perechen_doc.zip", SHA256: sha256Hex(doc)}}}
	if err := WriteManifest(filepath.Join(base, "2026-11-26_17-50"), m); err != nil {
		t.Fatal(err)
	}
	return base
}

func blindConfig(srv *httptest.Server, base string) Config {
	return Config{
		BaseURL: srv.URL, OutputDir: base, Sources: DefaultSources, Feeds: nil,
		Timeout: 5 * time.Second, Attempts: 1, Extract: true, MakeLatest: true, MarkRead: true,
	}
}

func listRuns(t *testing.T, base string) []string {
	runs, err := runDirsDesc(base)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestBlindRunWithNothingNewLeavesNoFolder(t *testing.T) {
	doc := zipOf(t, "26.11.2026.doc", "word")
	mvk, oonR, oonE := []byte("<mvk/>"), []byte("<oon-ru/>"), []byte("<oon-en/>")
	base := prevRuns(t, doc, mvk, oonR, oonE)
	before := listRuns(t, base)

	srv := blindPortal(t, doc, mvk, oonR, oonE)
	if err := runOnce(blindConfig(srv, base)); err != nil {
		t.Fatalf("прогон без реальных изменений не должен считаться ошибочным: %v", err)
	}
	after := listRuns(t, base)
	if len(after) != len(before) {
		t.Fatalf("появилась папка с дублями: %v", after)
	}
	if _, err := os.Lstat(filepath.Join(base, "latest")); err == nil {
		t.Fatal("симлинк latest не должен указывать на удалённую папку")
	}
}

func TestBlindRunKeepsRealChangeAndError(t *testing.T) {
	oldDoc := zipOf(t, "26.11.2026.doc", "word")
	newDoc := zipOf(t, "27.11.2026.doc", "word NEW")
	mvk, oonR, oonE := []byte("<mvk/>"), []byte("<oon-ru/>"), []byte("<oon-en/>")
	base := prevRuns(t, oldDoc, mvk, oonR, oonE)

	srv := blindPortal(t, newDoc, mvk, oonR, oonE)
	err := runOnce(blindConfig(srv, base))
	if !errors.Is(err, errPartialRun) {
		t.Fatalf("новый Word при недоступном XML — это частичный прогон, got %v", err)
	}
	runs := listRuns(t, base)
	if len(runs) != 4 {
		t.Fatalf("ожидалась одна новая папка, got %v", runs)
	}
	newRun := filepath.Join(base, runs[0])
	if _, err := os.Stat(filepath.Join(newRun, "terrorism", "perechen_doc.zip")); err != nil {
		t.Fatal("изменившийся Word должен сохраниться")
	}
	for _, dup := range []string{"mvk", "oon"} {
		if _, err := os.Stat(filepath.Join(newRun, dup)); err == nil {
			t.Fatalf("дубль раздела %s не должен сохраняться", dup)
		}
	}
}

func TestSummaryShowsUnchangedNote(t *testing.T) {
	body := summarizeRun("", []ItemResult{{Section: "mvk", Title: "МВК", Status: StatusUnchanged, Note: "совпадает с копией"}})
	if !strings.Contains(body, "совпадает с копией") {
		t.Fatal(body)
	}
}

func TestPruneProtectsEachListFormat(t *testing.T) {
	base := t.TempDir()
	put(t, filepath.Join(base, "2026-11-26_17-50/terrorism/perechen_xml.zip"), []byte("x"))
	put(t, filepath.Join(base, "2026-11-26_17-50/terrorism/perechen_doc.zip"), []byte("d"))
	put(t, filepath.Join(base, "2026-11-27_09-06/terrorism/perechen_doc.zip"), []byte("d"))
	put(t, filepath.Join(base, "2026-11-28_09-00/oon/perechen_oon-rus.xml"), []byte("o"))
	removed, err := PruneOldRuns(base, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 0 {
		t.Fatalf("папка с последним XML не должна удаляться: removed %v", removed)
	}
}

func TestFingerprintIgnoresCopies(t *testing.T) {
	cfg := setupCheckDir(t, nil)
	fp1 := checkFingerprint(cfg.CheckFile, cfg.OutputDir)
	data, err := os.ReadFile(filepath.Join(cfg.OutputDir, "2026-09-19_08-41/mvk/perechen_mvk.xml"))
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(cfg.OutputDir, "2026-11-27_09-06/mvk/perechen_mvk.xml"), data)
	if fp2 := checkFingerprint(cfg.CheckFile, cfg.OutputDir); fp2 != fp1 {
		t.Fatal("копия того же перечня не должна менять отпечаток")
	}
	put(t, filepath.Join(cfg.OutputDir, "2026-11-28_09-06/mvk/perechen_mvk.xml"), append(data, ' '))
	if fp3 := checkFingerprint(cfg.CheckFile, cfg.OutputDir); fp3 == fp1 {
		t.Fatal("новое содержимое перечня должно менять отпечаток")
	}
}
