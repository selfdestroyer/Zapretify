package updater

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// UpdateCompatibleAssets stages the pinned Flowseal 1.x resources on disk.
// A failed download never leaves a partially updated catalog or asset set.
func UpdateCompatibleAssets(listsDir, appDir string, validators ...func(string) error) (*AssetUpdateSummary, error) {
	return updateCompatibleAssets(listsDir, appDir, UpdateUpstreamAssets, validators...)
}

func updateCompatibleAssets(listsDir, appDir string, sync func(string, string) (*AssetUpdateSummary, error), validators ...func(string) error) (*AssetUpdateSummary, error) {
	previous, err := PrepareAssetsBackup(listsDir, appDir)
	if err != nil {
		return nil, fmt.Errorf("не удалось сохранить текущие базы: %w", err)
	}
	defer DiscardAssetsBackup(previous)

	work, err := os.MkdirTemp(appDir, ".asset-update-")
	if err != nil {
		return nil, fmt.Errorf("не удалось подготовить папку обновления: %w", err)
	}
	defer os.RemoveAll(work)
	if err := os.CopyFS(work, os.DirFS(previous)); err != nil {
		return nil, err
	}
	workLists := filepath.Join(work, "lists")
	summary, err := sync(workLists, work)
	if err != nil {
		return nil, err
	}
	if len(summary.FailedFiles) > 0 {
		return nil, fmt.Errorf("комплект Flowseal не применён, отсутствуют файлы: %s", strings.Join(summary.FailedFiles, ", "))
	}
	if len(summary.UpdatedFiles) == 0 {
		return summary, nil
	}

	for _, validate := range validators {
		if err := validate(work); err != nil {
			return nil, fmt.Errorf("каталог не прошёл проверку: %w", err)
		}
	}

	livePaths := assetPaths(listsDir, appDir)
	contents := make(map[string][]byte)
	for name, path := range assetPaths(workLists, work) {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		old, err := os.ReadFile(filepath.Join(previous, filepath.FromSlash(name)))
		if err == nil && bytes.Equal(data, old) {
			continue
		}
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if _, ok := livePaths[name]; !ok {
			bin := strings.TrimPrefix(name, "bin/")
			if bin == name || !validBinName(bin) {
				return nil, fmt.Errorf("недопустимый путь обновления баз: %s", name)
			}
			livePaths[name] = filepath.Join(appDir, "bin", bin)
		}
		contents[name] = data
	}
	err = applyAssetFiles(livePaths, contents, previous, func() error { return CommitAssetsBackup(appDir, previous) })
	if err != nil {
		return nil, err
	}
	return summary, nil
}

// The backup directory remains in place until the last write succeeds.
func applyAssetFiles(live map[string]string, contents map[string][]byte, previous string, commit func() error) error {
	keys := make([]string, 0, len(contents))
	for name := range contents {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	applied := make([]string, 0, len(keys))
	revert := func(cause error) error {
		out := cause
		for i := len(applied) - 1; i >= 0; i-- {
			name := applied[i]
			data, err := os.ReadFile(filepath.Join(previous, filepath.FromSlash(name)))
			if os.IsNotExist(err) {
				err = os.Remove(live[name])
			} else if err == nil {
				err = writeFileAtomic(live[name], data, 0644)
			}
			if err != nil && !os.IsNotExist(err) {
				out = errors.Join(out, fmt.Errorf("не удалось вернуть %s: %w", name, err))
			}
		}
		return out
	}
	for _, name := range keys {
		if err := os.MkdirAll(filepath.Dir(live[name]), 0755); err != nil {
			return revert(err)
		}
		if err := writeFileAtomic(live[name], contents[name], 0644); err != nil {
			return revert(fmt.Errorf("%s: %w", name, err))
		}
		applied = append(applied, name)
	}
	if err := commit(); err != nil {
		return revert(err)
	}
	return nil
}
