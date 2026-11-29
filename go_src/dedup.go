package main

// Сверка скачанного с уже сохранённым.
//
// Зачем: когда лента событий кабинета не отвечает, runOnce скачивает все
// каталоги «на всякий случай». Без сверки каждый такой прогон создавал
// папку с копиями тех же файлов и письмо «ИЗМЕНИЛОСЬ: …», хотя перечни
// не менялись (так было 27.11.2026). Теперь файл, совпадающий по sha256
// с последней сохранённой копией, не сохраняется и считается «без изменений».

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// PreviousArchive ищет последнюю сохранённую копию архива name раздела
// section в папках прогонов, кроме currentRun. Возвращает имя папки и
// sha256 копии (из manifest.json, а если его нет — считает по файлу).
func PreviousArchive(base, currentRun, section, name string) (run, hash string, ok bool) {
	runs, err := runDirsDesc(base)
	if err != nil {
		return "", "", false
	}
	for _, r := range runs {
		if r == currentRun {
			continue
		}
		path := filepath.Join(base, r, section, name)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		if h := manifestHash(filepath.Join(base, r), name); h != "" {
			return r, h, true
		}
		h, err := sha256File(path)
		if err != nil {
			return "", "", false
		}
		return r, h, true
	}
	return "", "", false
}

// manifestHash достаёт sha256 архива из manifest.json папки прогона.
func manifestHash(runDir, archive string) string {
	data, err := os.ReadFile(filepath.Join(runDir, "manifest.json"))
	if err != nil {
		return ""
	}
	var m Manifest
	if json.Unmarshal(data, &m) != nil {
		return ""
	}
	for _, f := range m.Files {
		if f.Archive == archive && len(f.SHA256) == 64 {
			return f.SHA256
		}
	}
	return ""
}

// removeEmptyRunDir убирает пустые подпапки разделов и саму папку прогона,
// если в неё ничего не легло. Возвращает true, если папка удалена.
func removeEmptyRunDir(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return os.IsNotExist(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			_ = os.Remove(filepath.Join(dir, e.Name())) // удалится, только если пустая
		}
	}
	return os.Remove(dir) == nil
}
