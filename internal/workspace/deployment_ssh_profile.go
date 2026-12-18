package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pkg/sftp"
)

func runSFTPProfileBatchOutput(ctx context.Context, server DeploymentServer, lines []string, emit func(GoEvent)) (string, error) {
	if server.SSHProfile == nil {
		return "", errors.New("SSH profile credentials are unavailable")
	}
	connection, err := ConnectSSH(ctx, server.SSHProfile.Configuration, server.SSHProfile.Secret)
	if err != nil {
		return "", err
	}
	stopOnCancel := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stopOnCancel()
	defer connection.Close()
	client, err := connection.NewSFTPClient()
	if err != nil {
		return "", err
	}
	defer client.Close()

	if emit != nil {
		name := server.SSHProfile.Configuration.Name
		if name == "" {
			name = SSHConfigurationLabel(server.SSHProfile.Configuration)
		}
		emit(GoEvent{Action: "command", Output: renderTaskCommand([]string{"sftp", "--profile", name, "-b", "-"})})
	}

	var output strings.Builder
	for _, line := range lines {
		if err := ctx.Err(); err != nil {
			return output.String(), err
		}
		result, err := executeSFTPProfileCommand(ctx, client, line)
		if err != nil {
			return output.String(), fmt.Errorf("SFTP operation failed: %w", err)
		}
		if result != "" {
			output.WriteString(result)
			if !strings.HasSuffix(result, "\n") {
				output.WriteByte('\n')
			}
		}
	}
	if emit != nil && output.Len() > 0 {
		for _, line := range strings.Split(strings.TrimSuffix(output.String(), "\n"), "\n") {
			emit(GoEvent{Action: "output", Output: line, Stream: GoStdout})
		}
	}
	return output.String(), nil
}

func executeSFTPProfileCommand(ctx context.Context, client *sftp.Client, line string) (string, error) {
	words, err := splitSFTPBatchCommand(line)
	if err != nil {
		return "", err
	}
	if len(words) == 0 {
		return "", nil
	}
	switch words[0] {
	case "ls":
		if len(words) != 3 || words[1] != "-l" {
			return "", errors.New("unsupported SFTP listing command")
		}
		return sftpProfileListing(client, words[2])
	case "mkdir":
		if len(words) == 2 {
			return "", client.Mkdir(words[1])
		}
		if len(words) == 3 && words[1] == "-p" {
			return "", client.MkdirAll(words[2])
		}
		return "", errors.New("unsupported SFTP mkdir command")
	case "rename":
		if len(words) != 3 {
			return "", errors.New("unsupported SFTP rename command")
		}
		return "", client.Rename(words[1], words[2])
	case "rm":
		if len(words) == 2 {
			return "", client.Remove(words[1])
		}
		if len(words) == 3 && words[1] == "-r" {
			return "", removeSFTPProfilePath(client, words[2])
		}
		return "", errors.New("unsupported SFTP rm command")
	case "put":
		if len(words) != 4 || words[1] != "-p" {
			return "", errors.New("unsupported SFTP put command")
		}
		return "", uploadSFTPProfileFile(ctx, client, words[2], words[3])
	case "get":
		recursive := false
		arguments := words[1:]
		for len(arguments) > 2 && strings.HasPrefix(arguments[0], "-") {
			option := arguments[0]
			switch option {
			case "-r":
				recursive = true
			case "-p":
			default:
				return "", errors.New("unsupported SFTP get option")
			}
			arguments = arguments[1:]
		}
		if len(arguments) != 2 {
			return "", errors.New("unsupported SFTP get command")
		}
		return "", downloadSFTPProfilePath(ctx, client, arguments[0], arguments[1], recursive)
	default:
		return "", fmt.Errorf("unsupported SFTP command %q", words[0])
	}
}

func splitSFTPBatchCommand(line string) ([]string, error) {
	var words []string
	var word strings.Builder
	quoted, escaped, started := false, false, false
	for _, character := range line {
		if escaped {
			word.WriteRune(character)
			escaped, started = false, true
			continue
		}
		if quoted && character == '\\' {
			escaped = true
			continue
		}
		if character == '"' {
			quoted = !quoted
			started = true
			continue
		}
		if !quoted && (character == ' ' || character == '\t') {
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
			continue
		}
		word.WriteRune(character)
		started = true
	}
	if escaped || quoted {
		return nil, errors.New("invalid quoted SFTP batch command")
	}
	if started {
		words = append(words, word.String())
	}
	return words, nil
}

func sftpProfileListing(client *sftp.Client, remotePath string) (string, error) {
	entries, err := client.ReadDir(remotePath)
	if err != nil {
		return "", err
	}
	var output strings.Builder
	for _, entry := range entries {
		info, err := client.Lstat(path.Join(remotePath, entry.Name()))
		if err != nil {
			return "", err
		}
		mode := info.Mode().String()
		if info.Mode()&os.ModeSymlink != 0 {
			mode = "l" + mode[1:]
		}
		fmt.Fprintf(&output, "%s 1 nativeidea nativeidea %d %s %s\n", mode, info.Size(), info.ModTime().Format("Jan 2 2006"), entry.Name())
	}
	return output.String(), nil
}

func removeSFTPProfilePath(client *sftp.Client, remotePath string) error {
	info, err := client.Lstat(remotePath)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return client.Remove(remotePath)
	}
	entries, err := client.ReadDir(remotePath)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := removeSFTPProfilePath(client, path.Join(remotePath, entry.Name())); err != nil {
			return err
		}
	}
	return client.RemoveDirectory(remotePath)
}

func uploadSFTPProfileFile(ctx context.Context, client *sftp.Client, localPath, remotePath string) error {
	localInfo, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	if !localInfo.Mode().IsRegular() {
		return errors.New("SFTP upload accepts regular files only")
	}
	if err := client.MkdirAll(path.Dir(remotePath)); err != nil {
		return err
	}
	localFile, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer localFile.Close()
	remoteFile, err := client.OpenFile(remotePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(remoteFile, &contextReader{ctx: ctx, reader: localFile})
	closeErr := remoteFile.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := client.Chmod(remotePath, localInfo.Mode().Perm()); err != nil {
		return err
	}
	return client.Chtimes(remotePath, localInfo.ModTime(), localInfo.ModTime())
}

func downloadSFTPProfilePath(ctx context.Context, client *sftp.Client, remotePath, localPath string, recursive bool) error {
	info, err := client.Lstat(remotePath)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if !recursive {
			return errors.New("SFTP download of a directory requires recursive mode")
		}
		if err := os.MkdirAll(localPath, 0700); err != nil {
			return err
		}
		entries, err := client.ReadDir(remotePath)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := downloadSFTPProfilePath(ctx, client, path.Join(remotePath, entry.Name()), filepath.Join(localPath, entry.Name()), true); err != nil {
				return err
			}
		}
		if err := os.Chmod(localPath, info.Mode().Perm()); err != nil {
			return err
		}
		return os.Chtimes(localPath, info.ModTime(), info.ModTime())
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("SFTP download of symbolic links is not supported")
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0700); err != nil {
		return err
	}
	remoteFile, err := client.Open(remotePath)
	if err != nil {
		return err
	}
	defer remoteFile.Close()
	localFile, err := os.OpenFile(localPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(localFile, &contextReader{ctx: ctx, reader: remoteFile})
	closeErr := localFile.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Chmod(localPath, info.Mode().Perm()); err != nil {
		return err
	}
	return os.Chtimes(localPath, info.ModTime(), info.ModTime())
}
