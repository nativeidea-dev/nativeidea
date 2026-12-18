package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pkg/sftp"
)

func (f *Folder) runGoSSHProfile(ctx context.Context, task GoTask, target RunTarget, args, environment []string, directory string, emit func(GoEvent)) error {
	profile := target.SSHProfile
	connection, err := ConnectSSH(ctx, profile.Configuration, profile.Secret)
	if err != nil {
		return err
	}
	stopOnCancel := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stopOnCancel()
	defer connection.Close()

	remoteRoot := strings.TrimSpace(target.ProjectRoot)
	if remoteRoot == "" {
		remoteRoot = "~/" + runTargetProjectName(f.Path)
	}
	if strings.ContainsAny(remoteRoot, "\r\n\x00") {
		return errors.New("project folder on target contains an invalid character")
	}
	if target.SyncBeforeRun {
		if emit != nil {
			profileName := profile.Configuration.Name
			if profileName == "" {
				profileName = SSHConfigurationLabel(profile.Configuration)
			}
			emit(GoEvent{Action: "command", Stream: GoSystem, Output: "Synchronize project through SSH profile " + profileName + "\n"})
		}
		remoteRoot, err = resolveSSHRemoteRoot(ctx, connection, remoteRoot)
		if err != nil {
			return err
		}
		sftpClient, sftpErr := connection.NewSFTPClient()
		if sftpErr != nil {
			return sftpErr
		}
		defer sftpClient.Close()
		if err := sftpClient.MkdirAll(remoteRoot); err != nil {
			return fmt.Errorf("create remote project folder: %w", err)
		}
		if err := syncRunTargetProject(ctx, sftpClient, f.Path, remoteRoot, emit); err != nil {
			return err
		}
	}

	remoteDirectory := joinRemotePath(remoteRoot, directory)
	line := remoteCommandLine(remoteDirectory, environment, "go", args)
	displayLine := remoteCommandLine(remoteDirectory, nil, "go", args)
	return runSSHGoCommand(ctx, connection, line, displayLine, task, profile.Configuration, emit)
}

func (c *SSHConnection) NewSFTPClient() (*sftp.Client, error) {
	if c == nil || c.client == nil {
		return nil, errors.New("SSH connection is closed")
	}
	return sftp.NewClient(c.client)
}

func resolveSSHRemoteRoot(ctx context.Context, connection *SSHConnection, remoteRoot string) (string, error) {
	if remoteRoot == "~" || strings.HasPrefix(remoteRoot, "~/") {
		session, err := connection.NewSession()
		if err != nil {
			return "", err
		}
		home, outputErr := session.Output("printf '%s' \"$HOME\"")
		_ = session.Close()
		if outputErr != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", fmt.Errorf("resolve remote home directory: %w", outputErr)
		}
		homePath := strings.TrimSpace(string(home))
		if !path.IsAbs(homePath) {
			return "", errors.New("remote home directory is not an absolute path")
		}
		if remoteRoot == "~" {
			return path.Clean(homePath), nil
		}
		return path.Join(homePath, strings.TrimPrefix(remoteRoot, "~/")), nil
	}
	if strings.HasPrefix(remoteRoot, "~") {
		return "", errors.New("saved SSH profiles support only ~ and ~/ paths for remote project folders")
	}
	return path.Clean(remoteRoot), nil
}

func syncRunTargetProject(ctx context.Context, client *sftp.Client, localRoot, remoteRoot string, emit func(GoEvent)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	localRoot, err := filepath.Abs(localRoot)
	if err != nil {
		return err
	}
	rootInfo, err := os.Stat(localRoot)
	if err != nil {
		return err
	}
	directories := []runTargetRemoteDirectory{{path: remoteRoot, info: rootInfo}}
	err = filepath.WalkDir(localRoot, func(localPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		relative, err := filepath.Rel(localRoot, localPath)
		if err != nil {
			return err
		}
		if relative == "." {
			return nil
		}
		if excludedRunTargetPath(entry.Name()) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		remotePath := path.Join(remoteRoot, filepath.ToSlash(relative))
		info, err := os.Lstat(localPath)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			return syncRunTargetSymlink(client, localPath, remotePath)
		case info.IsDir():
			if err := client.MkdirAll(remotePath); err != nil {
				return fmt.Errorf("create remote directory %s: %w", filepath.ToSlash(relative), err)
			}
			directories = append(directories, runTargetRemoteDirectory{path: remotePath, info: info})
			return nil
		case info.Mode().IsRegular():
			uploaded, err := uploadRunTargetFile(ctx, client, localPath, remotePath, info)
			if err != nil {
				return fmt.Errorf("upload %s: %w", filepath.ToSlash(relative), err)
			}
			if emit != nil && uploaded {
				emit(GoEvent{Action: "output", Output: "Uploaded " + filepath.ToSlash(relative), Stream: GoStdout})
			}
			return nil
		default:
			return fmt.Errorf("cannot synchronize unsupported local file type %s", filepath.ToSlash(relative))
		}
	})
	if err != nil {
		return err
	}
	for index := len(directories) - 1; index >= 0; index-- {
		directory := directories[index]
		if err := client.Chmod(directory.path, directory.info.Mode().Perm()); err != nil {
			return fmt.Errorf("set remote directory permissions: %w", err)
		}
		if err := client.Chtimes(directory.path, directory.info.ModTime(), directory.info.ModTime()); err != nil {
			return fmt.Errorf("preserve remote directory timestamps: %w", err)
		}
	}
	return nil
}

type runTargetRemoteDirectory struct {
	path string
	info os.FileInfo
}

func excludedRunTargetPath(name string) bool {
	for _, pattern := range runTargetSyncExcludes {
		if pattern == name {
			return true
		}
		if matched, _ := filepath.Match(pattern, name); matched {
			return true
		}
	}
	return false
}

func syncRunTargetSymlink(client *sftp.Client, localPath, remotePath string) error {
	if _, err := client.Lstat(remotePath); err == nil {
		if err := client.Remove(remotePath); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	target, err := os.Readlink(localPath)
	if err != nil {
		return err
	}
	return client.Symlink(target, remotePath)
}

func uploadRunTargetFile(ctx context.Context, client *sftp.Client, localPath, remotePath string, info os.FileInfo) (bool, error) {
	if remoteInfo, err := client.Stat(remotePath); err == nil {
		if remoteInfo.Size() == info.Size() && remoteInfo.ModTime().Unix() == info.ModTime().Unix() {
			return false, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	localFile, err := os.Open(localPath)
	if err != nil {
		return false, err
	}
	defer localFile.Close()
	remoteFile, err := client.OpenFile(remotePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return false, err
	}
	_, copyErr := io.Copy(remoteFile, &contextReader{ctx: ctx, reader: localFile})
	closeErr := remoteFile.Close()
	if copyErr != nil {
		return false, copyErr
	}
	if closeErr != nil {
		return false, closeErr
	}
	if err := client.Chmod(remotePath, info.Mode().Perm()); err != nil {
		return false, err
	}
	if err := client.Chtimes(remotePath, info.ModTime(), info.ModTime()); err != nil {
		return false, err
	}
	return true, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

func runSSHGoCommand(ctx context.Context, connection *SSHConnection, command, displayCommand string,
	task GoTask, configuration SSHConfiguration, emit func(GoEvent)) error {
	session, err := connection.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	stdout := &goTaskOutput{report: emit, tests: task.Kind == GoTest, encodingName: task.OutputEncoding}
	stderr := &goTaskOutput{report: emit, stream: GoStderr, encodingName: task.OutputEncoding}
	if emit == nil {
		stdout.report = func(GoEvent) {}
		stderr.report = func(GoEvent) {}
	}
	session.Stdout, session.Stderr = stdout, stderr
	if emit != nil {
		profileName := configuration.Name
		if profileName == "" {
			profileName = SSHConfigurationLabel(configuration)
		}
		emit(GoEvent{Action: "command", Stream: GoSystem, Output: renderTaskCommand([]string{"ssh", profileName, displayCommand})})
	}
	err = session.Run(command)
	stdout.flush()
	stderr.flush()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
