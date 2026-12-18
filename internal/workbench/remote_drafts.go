package workbench

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const remoteDraftLimit = 32 << 20

type remoteDraftSnapshot struct {
	Path          string `json:"path"`
	Text          string `json:"text"`
	Baseline      string `json:"baseline,omitempty"`
	Encoding      string `json:"encoding,omitempty"`
	Endings       string `json:"endings,omitempty"`
	HasBOM        bool   `json:"hasBOM,omitempty"`
	NativeToASCII bool   `json:"nativeToASCII,omitempty"`
}

func remoteDraftDirectory(cacheRoot string) string { return cacheRoot + ".drafts" }

func remoteDraftFilename(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, "\x00\r\n") || filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return "", errors.New("remote draft path must be project-relative")
	}
	cleaned := filepath.ToSlash(filepath.Clean(filepath.FromSlash(name)))
	if _, err := remoteCacheRelative(cleaned); err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(cleaned))
	return hex.EncodeToString(digest[:]) + ".json", nil
}

func writeRemoteDraftSnapshot(cacheRoot string, draft remoteDraftSnapshot) error {
	filename, err := remoteDraftFilename(draft.Path)
	if err != nil {
		return err
	}
	data, err := json.Marshal(draft)
	if err != nil {
		return err
	}
	if len(data) > remoteDraftLimit {
		return errors.New("remote draft exceeds the recovery size limit")
	}
	directory := remoteDraftDirectory(cacheRoot)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("remote draft directory is not a regular directory")
	}
	if err := os.Chmod(directory, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	temporary := filename + "." + hex.EncodeToString(nonce[:]) + ".tmp"
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	removeTemporary := true
	defer func() {
		if removeTemporary {
			_ = root.Remove(temporary)
		}
	}()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := root.Rename(temporary, filename); err != nil {
		return fmt.Errorf("publish remote draft recovery file: %w", err)
	}
	removeTemporary = false
	return nil
}

func readRemoteDraftSnapshots(cacheRoot string) (map[string]remoteDraftSnapshot, error) {
	directory := remoteDraftDirectory(cacheRoot)
	info, err := os.Lstat(directory)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]remoteDraftSnapshot{}, nil
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, errors.New("remote draft directory is not a regular directory")
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	if len(entries) > 10000 {
		return nil, errors.New("remote draft directory contains too many entries")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	drafts := make(map[string]remoteDraftSnapshot, len(entries))
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		fileInfo, err := root.Lstat(entry.Name())
		if err != nil {
			return nil, err
		}
		if fileInfo.Mode()&os.ModeSymlink != 0 || !fileInfo.Mode().IsRegular() || fileInfo.Size() > remoteDraftLimit {
			return nil, errors.New("remote draft recovery entry is not a bounded regular file")
		}
		file, err := root.Open(entry.Name())
		if err != nil {
			return nil, err
		}
		data, readErr := io.ReadAll(io.LimitReader(file, remoteDraftLimit+1))
		closeErr := file.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		var draft remoteDraftSnapshot
		if err := json.Unmarshal(data, &draft); err != nil {
			return nil, err
		}
		filename, err := remoteDraftFilename(draft.Path)
		if err != nil || filename != entry.Name() {
			return nil, errors.New("remote draft recovery path does not match its entry")
		}
		drafts[filepath.ToSlash(filepath.Clean(filepath.FromSlash(draft.Path)))] = draft
	}
	return drafts, nil
}

func removeRemoteDraftSnapshot(cacheRoot, name string) error {
	filename, err := remoteDraftFilename(name)
	if err != nil {
		return err
	}
	directory := remoteDraftDirectory(cacheRoot)
	info, err := os.Lstat(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("remote draft directory is not a regular directory")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	removeErr := root.Remove(filename)
	closeErr := root.Close()
	if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		return removeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return nil
}

func validRemoteDraftBaseline(value string) bool {
	if value == "" {
		return true
	}
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validateRemoteDraft(draft remoteDraftSnapshot) error {
	if _, err := remoteDraftFilename(draft.Path); err != nil {
		return err
	}
	if !validRemoteDraftBaseline(draft.Baseline) {
		return errors.New("remote draft baseline is invalid")
	}
	if len(draft.Text) > remoteDraftLimit {
		return errors.New("remote draft exceeds the recovery size limit")
	}
	return nil
}
