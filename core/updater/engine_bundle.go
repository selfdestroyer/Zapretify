package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	EngineBundleVersion = "2.0.0"
	engineArchivePrefix = "zapret-discord-youtube-" + EngineBundleVersion + "/"
	engineArchiveURL    = "https://github.com/Flowseal/zapret-discord-youtube/releases/download/" +
		EngineBundleVersion + "/zapret-discord-youtube-" + EngineBundleVersion + ".zip"
	engineArchiveSHA256  = "d684dd566ff286a4c4fc5615e06455058859f01e98142e2853468a9509ac3d70"
	maxEngineArchiveSize = 8 << 20
	maxEngineFileSize    = 16 << 20
)

//go:embed engine_bundle_manifest.json
var trustedEngineManifest []byte

func EngineBundleDir(binDir string) string {
	return filepath.Join(binDir, "zapret2", EngineBundleVersion)
}

func verifiedEngineArchive(data []byte) (*zip.Reader, error) {
	if len(data) > maxEngineArchiveSize {
		return nil, fmt.Errorf("архив Zapret 2 слишком большой")
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != engineArchiveSHA256 {
		return nil, fmt.Errorf("контрольная сумма архива Zapret 2 не совпадает")
	}
	return zip.NewReader(bytes.NewReader(data), int64(len(data)))
}

func unpackEngineFiles(archive *zip.Reader, stage string, manifest map[string]string) error {
	found := make(map[string]bool)
	for _, f := range archive.File {
		if !strings.HasPrefix(f.Name, engineArchivePrefix) {
			return fmt.Errorf("некорректная структура архива Zapret 2")
		}
		name := strings.TrimPrefix(f.Name, engineArchivePrefix)
		if f.FileInfo().IsDir() || (!strings.HasPrefix(name, "bin/") && !strings.HasPrefix(name, "lua/")) {
			continue
		}
		expected, ok := manifest[name]
		if !ok || found[name] || !f.Mode().IsRegular() || f.UncompressedSize64 > maxEngineFileSize {
			return fmt.Errorf("недопустимый файл в комплекте Zapret 2: %s", name)
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(r, maxEngineFileSize+1))
		_ = r.Close()
		if err != nil {
			return err
		}
		if len(data) > maxEngineFileSize || fmt.Sprintf("%x", sha256.Sum256(data)) != expected {
			return fmt.Errorf("повреждён файл комплекта Zapret 2: %s", name)
		}
		dst := filepath.Join(stage, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0644); err != nil {
			return err
		}
		found[name] = true
	}
	return nil
}

func engineHashes() (map[string]string, error) {
	var hashes map[string]string
	if err := json.Unmarshal(trustedEngineManifest, &hashes); err != nil {
		return nil, err
	}
	if len(hashes) == 0 {
		return nil, fmt.Errorf("пустой список файлов комплекта Zapret 2")
	}
	return hashes, nil
}

func verifyEngineFiles(root string, hashes map[string]string) error {
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() && (rel == "." || rel == "bin" || rel == "lua") {
			return nil
		}
		if _, ok := hashes[rel]; !ok || entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("посторонний файл в комплекте Zapret 2: %s", rel)
		}
		return nil
	}); err != nil {
		return err
	}
	for relative, expected := range hashes {
		path := filepath.Join(root, filepath.FromSlash(relative))
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxEngineFileSize {
			return fmt.Errorf("отсутствует или повреждён файл Zapret 2: %s", relative)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != expected {
			return fmt.Errorf("контрольная сумма файла Zapret 2 не совпадает: %s", relative)
		}
	}
	return nil
}

func ValidateEngineBundle(root string) error {
	hashes, err := engineHashes()
	if err != nil {
		return err
	}
	return verifyEngineFiles(root, hashes)
}

// PrepareEngineBundle downloads only the approved Flowseal release and verifies
// every extracted file and both files supplied by Zapretify.
func PrepareEngineBundle(ctx context.Context, binDir string, catalog, license []byte) (string, error) {
	parent := filepath.Dir(EngineBundleDir(binDir))
	if err := os.MkdirAll(parent, 0755); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(parent, ".download-")
	if err != nil {
		return "", fmt.Errorf("нет доступа для записи комплекта Zapret 2: %w", err)
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(stage)
		}
	}()

	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, engineArchiveURL, nil)
	if err != nil {
		return "", err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Flowseal вернул HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxEngineArchiveSize+1))
	if err != nil {
		return "", err
	}
	archive, err := verifiedEngineArchive(data)
	if err != nil {
		return "", err
	}
	hashes, err := engineHashes()
	if err != nil {
		return "", err
	}
	if err := unpackEngineFiles(archive, stage, hashes); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stage, "strategies.json"), catalog, 0644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stage, "LICENSE.txt"), license, 0644); err != nil {
		return "", err
	}
	if err := verifyEngineFiles(stage, hashes); err != nil {
		return "", err
	}
	keep = true
	return stage, nil
}

func EngineBundleBackup(binDir string) string { return EngineBundleDir(binDir) + ".backup" }

// ReplaceEngineBundle verifies the candidate before exchanging directories.
func ReplaceEngineBundle(binDir, candidate string, validate func() error) error {
	if err := ValidateEngineBundle(candidate); err != nil {
		return err
	}
	return switchEngineBundle(EngineBundleDir(binDir), candidate, validate)
}

func switchEngineBundle(active, candidate string, validate func() error) error {
	pending, backup := active+".pending", active+".backup"
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		return fmt.Errorf("сначала требуется восстановить прерванное обновление Zapret 2")
	}
	if err := os.Rename(active, pending); err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		// A completely missing installation can be restored without a previous copy.
		if err := os.Rename(candidate, active); err != nil {
			return err
		}
		if err := validate(); err != nil {
			return errors.Join(err, os.Rename(active, candidate))
		}
		return nil
	}

	if err := os.Rename(candidate, active); err != nil {
		return errors.Join(err, os.Rename(pending, active))
	}
	revert := func(cause error) error {
		if err := os.Rename(active, candidate); err != nil {
			return errors.Join(cause, fmt.Errorf("не удалось освободить каталог для отката: %w", err))
		}
		return errors.Join(cause, os.Rename(pending, active))
	}

	if err := validate(); err != nil {
		return revert(err)
	}
	// The existing backup is kept intact until the candidate starts successfully.
	// If we are restoring that backup, its path has already been freed by the exchange.
	retired, err := os.MkdirTemp(filepath.Dir(active), ".retired-")
	if err != nil {
		return revert(err)
	}
	removeRetired := true
	defer func() {
		if removeRetired {
			_ = os.RemoveAll(retired)
		}
	}()
	oldBackup := filepath.Join(retired, "backup")
	if err := os.Rename(backup, oldBackup); err != nil && !os.IsNotExist(err) {
		return revert(err)
	}
	if err := os.Rename(pending, backup); err != nil {
		if _, statErr := os.Stat(oldBackup); statErr == nil {
			restoreErr := os.Rename(oldBackup, backup)
			removeRetired = restoreErr == nil
			err = errors.Join(err, restoreErr)
		}
		return revert(err)
	}
	return nil
}

// RecoverEngineBundle returns the previous active directory after an interrupted exchange.
func RecoverEngineBundle(binDir string) (bool, error) {
	active := EngineBundleDir(binDir)
	pending := active + ".pending"
	if _, err := os.Stat(pending); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(active), ".interrupted-")
	if err != nil {
		return false, err
	}
	removeStage := true
	defer func() {
		if removeStage {
			_ = os.RemoveAll(stage)
		}
	}()
	moved := filepath.Join(stage, "current")
	if err := os.Rename(active, moved); err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if err := os.Rename(pending, active); err != nil {
		if _, statErr := os.Stat(moved); statErr == nil {
			restoreErr := os.Rename(moved, active)
			removeStage = restoreErr == nil
			err = errors.Join(err, restoreErr)
		}
		return false, err
	}
	return true, nil
}
