package workspace

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/secsy/goftp"
)

const deploymentFTPTimeout = 30 * time.Second

func validateDeploymentFTPServer(server DeploymentServer) error {
	if server.Kind != DeploymentFTP && server.Kind != DeploymentFTPS {
		return fmt.Errorf("%s is not an FTP deployment", server.Kind)
	}
	host := strings.Trim(strings.TrimSpace(server.FTP.Host), "[]")
	if host == "" || strings.ContainsAny(host, "/\\@ \t\r\n?#\x00") {
		return errors.New("FTP host is invalid")
	}
	if server.FTP.Port < 0 || server.FTP.Port > 65535 {
		return errors.New("FTP port must be between 0 and 65535")
	}
	return nil
}

func deploymentFTPAddress(server DeploymentServer) (string, error) {
	if err := validateDeploymentFTPServer(server); err != nil {
		return "", err
	}
	host := strings.Trim(strings.TrimSpace(server.FTP.Host), "[]")
	port := server.FTP.Port
	if port == 0 {
		port = 21
	}
	return net.JoinHostPort(host, fmt.Sprint(port)), nil
}

type deploymentFTPClient interface {
	Close() error
	Delete(string) error
	Getwd() (string, error)
	Mkdir(string) (string, error)
	OpenRawConn() (goftp.RawConn, error)
	ReadDir(string) ([]os.FileInfo, error)
	Rename(string, string) error
	Retrieve(string, io.Writer) error
	Rmdir(string) error
	Stat(string) (os.FileInfo, error)
	Store(string, io.Reader) error
}

var dialDeploymentFTP = func(config goftp.Config, address string) (deploymentFTPClient, error) {
	return goftp.DialConfig(config, address)
}

func openDeploymentFTP(ctx context.Context, server DeploymentServer, emit func(GoEvent)) (deploymentFTPClient, error) {
	address, err := deploymentFTPAddress(server)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	host := strings.Trim(strings.TrimSpace(server.FTP.Host), "[]")
	config := goftp.Config{
		User:               strings.TrimSpace(server.FTP.User),
		Password:           server.FTP.Password,
		ConnectionsPerHost: 1,
		Timeout:            deploymentFTPTimeout,
		ActiveTransfers:    !server.FTP.Passive,
	}
	if config.User == "" {
		config.User = "anonymous"
		if config.Password == "" {
			config.Password = "anonymous@nativeidea"
		}
	}
	if server.Kind == DeploymentFTPS {
		config.TLSConfig = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	}
	if emit != nil {
		protocol := "ftp"
		if server.Kind == DeploymentFTPS {
			protocol = "ftps"
		}
		emit(GoEvent{Action: "command", Output: fmt.Sprintf("%s://%s", protocol, address)})
	}
	conn, err := dialDeploymentFTP(config, address)
	if err != nil {
		return nil, fmt.Errorf("FTP connection failed: %w", err)
	}
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if _, err := conn.Getwd(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("FTP login failed: %w", err)
	}
	return conn, nil
}

// DeploymentTestConnection checks an FTP or FTPS server without changing any
// remote files. The password must be supplied in server.FTP.Password by the
// caller and is never part of the persisted deployment settings.
func DeploymentTestConnection(ctx context.Context, server DeploymentServer) error {
	conn, err := openDeploymentFTP(ctx, server, nil)
	if err != nil {
		return err
	}
	return conn.Close()
}

func closeDeploymentFTP(conn deploymentFTPClient, operationErr error) error {
	if conn == nil {
		return operationErr
	}
	closeErr := conn.Close()
	if operationErr != nil {
		return operationErr
	}
	return closeErr
}

func deploymentFTPPath(server DeploymentServer, remote string) string {
	return deploymentSFTPPath(server.RootPath, remote)
}

func deploymentFTPList(conn deploymentFTPClient, server DeploymentServer, remote string) ([]DeploymentRemoteEntry, error) {
	remote = deploymentFTPPath(server, remote)
	if err := validateDeploymentFTPPath(remote); err != nil {
		return nil, err
	}
	entries, err := conn.ReadDir(remote)
	if err != nil {
		return nil, err
	}
	result := make([]DeploymentRemoteEntry, 0, len(entries))
	for _, entry := range entries {
		if entry == nil || entry.Name() == "." || entry.Name() == ".." || strings.TrimSpace(entry.Name()) == "" {
			continue
		}
		result = append(result, DeploymentRemoteEntry{
			Name:  entry.Name(),
			Path:  path.Join(remote, entry.Name()),
			IsDir: entry.IsDir(),
			Size:  entry.Size(),
			MTime: entry.ModTime(),
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].IsDir != result[j].IsDir {
			return result[i].IsDir
		}
		return result[i].Name < result[j].Name
	})
	return result, nil
}

func (f *Folder) deployFTPRemoteList(ctx context.Context, server DeploymentServer, remote string, emit func(GoEvent)) ([]DeploymentRemoteEntry, error) {
	conn, err := openDeploymentFTP(ctx, server, emit)
	if err != nil {
		return nil, err
	}
	entries, listErr := deploymentFTPList(conn, server, remote)
	return entries, closeDeploymentFTP(conn, listErr)
}

func (f *Folder) deploymentFTPWalkFiles(ctx context.Context, conn deploymentFTPClient, settings DeploymentSettings, server DeploymentServer, root string) ([]DeploymentRemoteEntry, error) {
	root = deploymentFTPPath(server, root)
	queue := []string{root}
	seen := make(map[string]struct{})
	var files []DeploymentRemoteEntry
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return files, err
		}
		current := queue[0]
		queue = queue[1:]
		if _, ok := seen[current]; ok {
			continue
		}
		seen[current] = struct{}{}
		entries, err := deploymentFTPList(conn, server, current)
		if err != nil {
			if len(files) == 0 {
				return nil, err
			}
			continue
		}
		for _, entry := range entries {
			relative := strings.TrimPrefix(strings.TrimPrefix(entry.Path, root), "/")
			if deploymentExcluded(relative, entry.Path, settings.Exclude, server.ExcludedPaths) {
				continue
			}
			if entry.IsDir {
				queue = append(queue, entry.Path)
			} else {
				files = append(files, entry)
			}
		}
	}
	return files, nil
}

func ftpRemoteIsDirectory(conn deploymentFTPClient, server DeploymentServer, remote string) (bool, error) {
	remote = deploymentFTPPath(server, remote)
	if err := validateDeploymentFTPPath(remote); err != nil {
		return false, err
	}
	info, statErr := conn.Stat(remote)
	if statErr == nil {
		return info.IsDir(), nil
	}
	if _, listErr := conn.ReadDir(remote); listErr == nil {
		return true, nil
	}
	return false, statErr
}

func ftpEnsureDirectory(conn deploymentFTPClient, server DeploymentServer, remote string) error {
	remote = deploymentFTPPath(server, remote)
	if err := validateDeploymentFTPPath(remote); err != nil {
		return err
	}
	if remote == "." || remote == "/" {
		return nil
	}
	if _, err := deploymentFTPList(conn, server, remote); err == nil {
		return nil
	}
	parent := path.Dir(remote)
	if parent != remote && parent != "." && parent != "/" {
		if err := ftpEnsureDirectory(conn, server, parent); err != nil {
			return err
		}
	}
	if _, err := conn.Mkdir(remote); err != nil {
		if _, checkErr := deploymentFTPList(conn, server, remote); checkErr == nil {
			return nil
		}
		return err
	}
	return nil
}

func ftpDownloadFile(conn deploymentFTPClient, remote, destination string, stamp time.Time, preserve bool) error {
	if err := validateDeploymentFTPPath(remote); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(destination), ".nativeidea-download-*")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if err := conn.Retrieve(remote, temporary); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryName, destination); err != nil {
		return err
	}
	if preserve && !stamp.IsZero() {
		return os.Chtimes(destination, stamp, stamp)
	}
	return nil
}

func ftpUploadFile(conn deploymentFTPClient, remote, source string, stamp time.Time, preserve bool) error {
	if err := validateDeploymentFTPPath(remote); err != nil {
		return err
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	if err := conn.Store(remote, input); err != nil {
		return err
	}
	if preserve && !stamp.IsZero() {
		return ftpSetTime(conn, remote, stamp)
	}
	return nil
}

func validateDeploymentFTPPath(remote string) error {
	if strings.ContainsAny(remote, "\r\n\x00") {
		return errors.New("FTP paths cannot contain newlines or NUL bytes")
	}
	for _, segment := range strings.Split(filepath.ToSlash(remote), "/") {
		if segment == ".." {
			return errors.New("FTP paths cannot traverse parent directories")
		}
	}
	return nil
}

func ftpSetTime(conn deploymentFTPClient, remote string, stamp time.Time) error {
	if err := validateDeploymentFTPPath(remote); err != nil {
		return err
	}
	raw, err := conn.OpenRawConn()
	if err != nil {
		return nil
	}
	defer raw.Close()
	_, features, err := raw.SendCommand("FEAT")
	if err != nil || !strings.Contains(strings.ToUpper(features), "MFMT") {
		return nil
	}
	code, message, err := raw.SendCommand("MFMT %s %s", stamp.UTC().Format("20060102150405"), remote)
	if err != nil {
		return err
	}
	if code < 200 || code >= 300 {
		return fmt.Errorf("FTP timestamp update failed: %s", message)
	}
	return nil
}

func (f *Folder) deployFTPUpload(ctx context.Context, settings DeploymentSettings, server DeploymentServer, paths []string, emit func(GoEvent)) (DeploymentTransferReport, error) {
	files, report, err := f.deploymentSFTPFiles(settings, server, paths)
	if err != nil {
		return report, err
	}
	conn, err := openDeploymentFTP(ctx, server, emit)
	if err != nil {
		return report, err
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return report, closeDeploymentFTP(conn, err)
		}
		remote, ok := f.deploymentRemotePath(server, file, settings)
		if !ok {
			report.Skipped++
			continue
		}
		remote = deploymentFTPPath(server, remote)
		if err := ftpEnsureDirectory(conn, server, path.Dir(remote)); err != nil {
			report.fail(file, err)
			continue
		}
		info, statErr := os.Stat(file)
		if statErr != nil {
			report.fail(file, statErr)
			continue
		}
		if err := ftpUploadFile(conn, remote, file, info.ModTime(), settings.PreserveTimestamps); err != nil {
			report.fail(file, err)
			continue
		}
		report.Files++
	}
	return report, closeDeploymentFTP(conn, nil)
}

func (f *Folder) deployFTPDownload(ctx context.Context, settings DeploymentSettings, server DeploymentServer, paths []string, emit func(GoEvent)) (DeploymentTransferReport, error) {
	conn, err := openDeploymentFTP(ctx, server, emit)
	if err != nil {
		return DeploymentTransferReport{}, err
	}
	var report DeploymentTransferReport
	for _, value := range paths {
		if err := ctx.Err(); err != nil {
			return report, closeDeploymentFTP(conn, err)
		}
		local, pathErr := f.deploymentLocalPath(value)
		if pathErr != nil {
			report.fail(value, pathErr)
			continue
		}
		remote, ok := f.deploymentRemotePath(server, local, settings)
		if !ok {
			report.Skipped++
			continue
		}
		remote = deploymentFTPPath(server, remote)
		isDir, dirErr := ftpRemoteIsDirectory(conn, server, remote)
		if dirErr != nil {
			report.fail(value, dirErr)
			continue
		}
		if !isDir {
			if err := validateDeploymentDestination(f.Path, local); err != nil {
				report.fail(value, err)
				continue
			}
			if err := ftpDownloadFile(conn, remote, local, time.Time{}, false); err != nil {
				report.fail(value, err)
			} else {
				report.Files++
			}
			continue
		}
		files, walkErr := f.deploymentFTPWalkFiles(ctx, conn, settings, server, remote)
		if walkErr != nil {
			report.fail(value, walkErr)
			continue
		}
		for _, file := range files {
			target, covered := f.deploymentLocalPathForRemote(server, file.Path, settings)
			if !covered {
				report.Skipped++
				continue
			}
			if err := validateDeploymentDestination(f.Path, target); err != nil {
				report.fail(target, err)
				continue
			}
			if err := ftpDownloadFile(conn, file.Path, target, file.MTime, settings.PreserveTimestamps); err != nil {
				report.fail(target, err)
			} else {
				report.Files++
			}
		}
	}
	return report, closeDeploymentFTP(conn, nil)
}

func (f *Folder) deployFTPDelete(ctx context.Context, settings DeploymentSettings, server DeploymentServer, paths []string, emit func(GoEvent)) (DeploymentTransferReport, error) {
	conn, err := openDeploymentFTP(ctx, server, emit)
	if err != nil {
		return DeploymentTransferReport{}, err
	}
	var report DeploymentTransferReport
	for _, value := range paths {
		if err := ctx.Err(); err != nil {
			return report, closeDeploymentFTP(conn, err)
		}
		local, pathErr := f.deploymentLocalPath(value)
		if pathErr != nil {
			report.fail(value, pathErr)
			continue
		}
		remote, ok := f.deploymentRemotePath(server, local, settings)
		if !ok || path.Clean(remote) == path.Clean(deploymentSFTPPath(server.RootPath, ".")) {
			report.Skipped++
			continue
		}
		remote = deploymentFTPPath(server, remote)
		isDir, dirErr := ftpRemoteIsDirectory(conn, server, remote)
		if dirErr != nil {
			report.fail(value, dirErr)
			continue
		}
		if err := ftpDeletePath(conn, server, remote, isDir); err != nil {
			report.fail(value, err)
		} else {
			report.Files++
		}
	}
	return report, closeDeploymentFTP(conn, nil)
}

func ftpDeletePath(conn deploymentFTPClient, server DeploymentServer, remote string, directory bool) error {
	if err := validateDeploymentFTPPath(remote); err != nil {
		return err
	}
	if !directory {
		return conn.Delete(remote)
	}
	entries, err := deploymentFTPList(conn, server, remote)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ftpDeletePath(conn, server, entry.Path, entry.IsDir); err != nil {
			return err
		}
	}
	return conn.Rmdir(remote)
}

func (f *Folder) deployFTPCompare(ctx context.Context, settings DeploymentSettings, server DeploymentServer, value string, emit func(GoEvent)) ([]DeploymentSyncEntry, error) {
	local, err := f.deploymentLocalPath(value)
	if err != nil {
		return nil, err
	}
	remoteRoot, ok := f.deploymentRemotePath(server, local, settings)
	if !ok {
		return nil, errors.New("path is not covered by the deployment mappings")
	}
	conn, err := openDeploymentFTP(ctx, server, emit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	entries := make(map[string]DeploymentSyncEntry)
	addLocal := func(file string) {
		remote, covered := f.deploymentRemotePath(server, file, settings)
		if !covered {
			return
		}
		info, statErr := os.Stat(file)
		if statErr != nil || !info.Mode().IsRegular() {
			return
		}
		relative, relErr := filepath.Rel(f.Path, file)
		if relErr != nil || !filepath.IsLocal(relative) {
			return
		}
		key := filepath.ToSlash(relative)
		entries[key] = DeploymentSyncEntry{Path: key, RemotePath: remote, Local: &DeploymentFileStamp{Size: info.Size(), MTime: info.ModTime()}}
	}
	if info, statErr := os.Stat(local); statErr == nil && info.IsDir() {
		files, walkErr := f.deploymentFiles(local, settings, server)
		if walkErr != nil {
			return nil, walkErr
		}
		for _, file := range files {
			addLocal(file)
		}
	} else {
		addLocal(local)
	}
	remoteFiles, walkErr := f.deploymentFTPWalkFiles(ctx, conn, settings, server, remoteRoot)
	if walkErr != nil {
		return nil, walkErr
	}
	for _, remoteFile := range remoteFiles {
		localPath, covered := f.deploymentLocalPathForRemote(server, remoteFile.Path, settings)
		if !covered {
			continue
		}
		projectRelative, relErr := filepath.Rel(f.Path, localPath)
		if relErr != nil || !filepath.IsLocal(projectRelative) {
			continue
		}
		key := filepath.ToSlash(projectRelative)
		entry := entries[key]
		entry.Path, entry.RemotePath = key, remoteFile.Path
		entry.Remote = &DeploymentFileStamp{Size: remoteFile.Size, MTime: remoteFile.MTime}
		entries[key] = entry
	}
	out := make([]DeploymentSyncEntry, 0, len(entries))
	for _, entry := range entries {
		entry.Status = deploymentStatus(entry.Local, entry.Remote)
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (f *Folder) deployFTPRemoteMkdir(ctx context.Context, server DeploymentServer, target string, emit func(GoEvent)) error {
	conn, err := openDeploymentFTP(ctx, server, emit)
	if err != nil {
		return err
	}
	target = deploymentFTPPath(server, target)
	if err := validateDeploymentFTPPath(target); err != nil {
		return closeDeploymentFTP(conn, err)
	}
	_, operationErr := conn.Mkdir(target)
	return closeDeploymentFTP(conn, operationErr)
}

func (f *Folder) deployFTPRemoteRename(ctx context.Context, server DeploymentServer, oldPath, newPath string, emit func(GoEvent)) error {
	conn, err := openDeploymentFTP(ctx, server, emit)
	if err != nil {
		return err
	}
	oldPath, newPath = deploymentFTPPath(server, oldPath), deploymentFTPPath(server, newPath)
	if err := validateDeploymentFTPPath(oldPath); err != nil {
		return closeDeploymentFTP(conn, err)
	}
	if err := validateDeploymentFTPPath(newPath); err != nil {
		return closeDeploymentFTP(conn, err)
	}
	operationErr := conn.Rename(oldPath, newPath)
	return closeDeploymentFTP(conn, operationErr)
}

func (f *Folder) deployFTPRemoteDelete(ctx context.Context, server DeploymentServer, remote string, directory bool, emit func(GoEvent)) error {
	conn, err := openDeploymentFTP(ctx, server, emit)
	if err != nil {
		return err
	}
	operationErr := ftpDeletePath(conn, server, deploymentFTPPath(server, remote), directory)
	return closeDeploymentFTP(conn, operationErr)
}

func ftpDownloadDirectory(conn deploymentFTPClient, server DeploymentServer, remote, destination string, preserve bool) error {
	entries, err := deploymentFTPList(conn, server, remote)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(destination, 0700); err != nil {
		return err
	}
	for _, entry := range entries {
		target := filepath.Join(destination, entry.Name)
		if entry.IsDir {
			if err := ftpDownloadDirectory(conn, server, entry.Path, target, preserve); err != nil {
				return err
			}
			continue
		}
		if err := ftpDownloadFile(conn, entry.Path, target, entry.MTime, preserve); err != nil {
			return err
		}
	}
	return nil
}

func (f *Folder) deployFTPRemoteDownload(ctx context.Context, server DeploymentServer, remote, destination string, emit func(GoEvent)) error {
	conn, err := openDeploymentFTP(ctx, server, emit)
	if err != nil {
		return err
	}
	remote = deploymentFTPPath(server, remote)
	isDir, dirErr := ftpRemoteIsDirectory(conn, server, remote)
	if dirErr != nil {
		return closeDeploymentFTP(conn, dirErr)
	}
	if isDir {
		err = ftpDownloadDirectory(conn, server, remote, destination, false)
	} else {
		err = ftpDownloadFile(conn, remote, destination, time.Time{}, false)
	}
	return closeDeploymentFTP(conn, err)
}

func (f *Folder) deployFTPReadRemoteFile(ctx context.Context, server DeploymentServer, remote string, emit func(GoEvent)) ([]byte, error) {
	conn, err := openDeploymentFTP(ctx, server, emit)
	if err != nil {
		return nil, err
	}
	remote = deploymentFTPPath(server, remote)
	if err := validateDeploymentFTPPath(remote); err != nil {
		return nil, closeDeploymentFTP(conn, err)
	}
	info, err := conn.Stat(remote)
	if err != nil {
		return nil, closeDeploymentFTP(conn, err)
	}
	if info.IsDir() {
		return nil, closeDeploymentFTP(conn, ErrRegular)
	}
	if info.Size() > DeploymentTextPreviewLimit {
		return nil, closeDeploymentFTP(conn, ErrDeploymentPreviewTooLarge)
	}
	output := &deploymentPreviewBuffer{}
	if err := conn.Retrieve(remote, output); err != nil {
		return nil, closeDeploymentFTP(conn, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, closeDeploymentFTP(conn, err)
	}
	if output.tooLarge || int64(output.data.Len()) > DeploymentTextPreviewLimit {
		return nil, closeDeploymentFTP(conn, ErrDeploymentPreviewTooLarge)
	}
	if err := closeDeploymentFTP(conn, nil); err != nil {
		return nil, err
	}
	return output.data.Bytes(), nil
}

type deploymentPreviewBuffer struct {
	data     bytes.Buffer
	tooLarge bool
}

func (buffer *deploymentPreviewBuffer) Write(value []byte) (int, error) {
	remaining := int(DeploymentTextPreviewLimit+1) - buffer.data.Len()
	if remaining > 0 {
		count := min(len(value), remaining)
		_, _ = buffer.data.Write(value[:count])
		buffer.tooLarge = buffer.tooLarge || count < len(value)
	} else if len(value) > 0 {
		buffer.tooLarge = true
	}
	return len(value), nil
}

type ftpUploadFileEntry struct {
	local  string
	remote string
}

func ftpUploadEntries(paths []string, projectRoot, target string) ([]ftpUploadFileEntry, DeploymentTransferReport) {
	var report DeploymentTransferReport
	var files []ftpUploadFileEntry
	target = path.Clean(target)
	for _, value := range paths {
		local := value
		if !filepath.IsAbs(local) {
			local = filepath.Join(projectRoot, filepath.FromSlash(local))
		}
		local, err := filepath.Abs(local)
		if err != nil {
			report.fail(value, err)
			continue
		}
		info, statErr := os.Stat(local)
		if statErr != nil {
			report.fail(value, statErr)
			continue
		}
		if info.IsDir() {
			base := filepath.Base(local)
			walkErr := filepath.WalkDir(local, func(current string, entry os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
					return nil
				}
				relative, relErr := filepath.Rel(local, current)
				if relErr != nil {
					return relErr
				}
				files = append(files, ftpUploadFileEntry{local: current, remote: path.Join(target, base, filepath.ToSlash(relative))})
				return nil
			})
			if walkErr != nil {
				report.fail(value, walkErr)
			}
			continue
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			report.fail(value, errors.New("remote host upload accepts regular files only"))
			continue
		}
		files = append(files, ftpUploadFileEntry{local: local, remote: path.Join(target, filepath.Base(local))})
	}
	return files, report
}

func (f *Folder) deployFTPRemoteUpload(ctx context.Context, server DeploymentServer, paths []string, target string, emit func(GoEvent)) (DeploymentTransferReport, error) {
	target = deploymentFTPPath(server, target)
	files, report := ftpUploadEntries(paths, f.Path, target)
	conn, err := openDeploymentFTP(ctx, server, emit)
	if err != nil {
		return report, err
	}
	if err := ftpEnsureDirectory(conn, server, target); err != nil {
		return report, closeDeploymentFTP(conn, err)
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return report, closeDeploymentFTP(conn, err)
		}
		if err := ftpEnsureDirectory(conn, server, path.Dir(file.remote)); err != nil {
			report.fail(file.local, err)
			continue
		}
		info, statErr := os.Stat(file.local)
		if statErr != nil {
			report.fail(file.local, statErr)
			continue
		}
		if err := ftpUploadFile(conn, file.remote, file.local, info.ModTime(), false); err != nil {
			report.fail(file.local, err)
		} else {
			report.Files++
		}
	}
	return report, closeDeploymentFTP(conn, nil)
}
