//go:build darwin || linux

package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const terminalZshEnv = `
_nativeidea_zdotdir=$ZDOTDIR
_nativeidea_events=$NATIVEIDEA_TERMINAL_EVENTS
ZDOTDIR=${NATIVEIDEA_USER_ZDOTDIR:-$HOME}
unset NATIVEIDEA_TERMINAL_EVENTS NATIVEIDEA_USER_ZDOTDIR
[[ -f $ZDOTDIR/.zshenv ]] && source "$ZDOTDIR/.zshenv"
_nativeidea_user_zdotdir=${ZDOTDIR:-$HOME}
ZDOTDIR=$_nativeidea_zdotdir
`

const terminalZshProfile = `
ZDOTDIR=$_nativeidea_user_zdotdir
[[ -f $ZDOTDIR/.zprofile ]] && source "$ZDOTDIR/.zprofile"
_nativeidea_user_zdotdir=${ZDOTDIR:-$HOME}
ZDOTDIR=$_nativeidea_zdotdir
`

const terminalZshRC = `
ZDOTDIR=$_nativeidea_user_zdotdir
[[ -f $ZDOTDIR/.zshrc ]] && source "$ZDOTDIR/.zshrc"
_nativeidea_preexec() {
  [[ -p $_nativeidea_events ]] && builtin printf 'C\n' >> "$_nativeidea_events"
  builtin printf '\033]133;C\007'
}
_nativeidea_precmd() {
  local code=$?
  builtin printf '\033]7;file://localhost%s\007' "$PWD"
  [[ -p $_nativeidea_events ]] && builtin printf 'D %s\n' "$code" >> "$_nativeidea_events"
  builtin printf '\033]133;D;%s\007' "$code"
}
preexec_functions+=(_nativeidea_preexec)
precmd_functions=(_nativeidea_precmd "${precmd_functions[@]}")
if [[ $HISTFILE == "$_nativeidea_zdotdir"/* ]]; then
  HISTFILE="${ZDOTDIR:-$HOME}/.zsh_history"
fi
unset _nativeidea_user_zdotdir _nativeidea_zdotdir
`

const terminalBashRC = `
_nativeidea_events=$NATIVEIDEA_TERMINAL_EVENTS
_nativeidea_login=$NATIVEIDEA_TERMINAL_LOGIN
unset NATIVEIDEA_TERMINAL_EVENTS NATIVEIDEA_TERMINAL_LOGIN
if [[ $_nativeidea_login == 1 ]]; then
  [[ -f /etc/profile ]] && source /etc/profile
  if [[ -f ~/.bash_profile ]]; then source ~/.bash_profile
  elif [[ -f ~/.bash_login ]]; then source ~/.bash_login
  elif [[ -f ~/.profile ]]; then source ~/.profile
  fi
elif [[ -f ~/.bashrc ]]; then source ~/.bashrc
fi
unset _nativeidea_login
_nativeidea_precmd() {
  local code=$?
  builtin printf '\033]7;file://localhost%s\007' "$PWD"
  [[ -p $_nativeidea_events ]] && builtin printf 'D %s\n' "$code" >> "$_nativeidea_events"
  builtin printf '\033]133;D;%s\007' "$code"
  return "$code"
}
case "$(declare -p PROMPT_COMMAND 2>/dev/null)" in
  'declare -a '*) PROMPT_COMMAND=(_nativeidea_precmd "${PROMPT_COMMAND[@]}");;
  *) PROMPT_COMMAND="_nativeidea_precmd${PROMPT_COMMAND:+; $PROMPT_COMMAND}";;
esac
# Bash 4.4 and newer expand PS0 immediately before running a command.
PS0="${PS0-}"'$(if [[ -p $_nativeidea_events ]]; then builtin printf "C\n" >> "$_nativeidea_events"; fi; builtin printf "\033]133;C\007")'
`

const terminalFishInit = `
set -g _nativeidea_events $NATIVEIDEA_TERMINAL_EVENTS
set -e NATIVEIDEA_TERMINAL_EVENTS
function _nativeidea_preexec --on-event fish_preexec
  if test -p "$_nativeidea_events"; printf 'C\n' >> "$_nativeidea_events"; end
  printf '\e]133;C\a'
end
function _nativeidea_postexec --on-event fish_postexec
  set -l code $status
  printf '\e]7;file://localhost%s\a' "$PWD"
  if test -p "$_nativeidea_events"; printf 'D %s\n' "$code" >> "$_nativeidea_events"; end
  printf '\e]133;D;%s\a' "$code"
end
function _nativeidea_prompt --on-event fish_prompt
  printf '\e]7;file://localhost%s\a' "$PWD"
end
`

// OpenTerminalIntegration passes per-terminal shell events through a private
// FIFO. NSGo retains ownership of the PTY, input, resize and process exit.
func OpenTerminalIntegration(command, env []string) (*TerminalIntegration, error) {
	login := len(command) == 0
	shell := ""
	arguments := []string(nil)
	if login {
		shell = os.Getenv("SHELL")
		if shell == "" {
			if runtime.GOOS == "darwin" {
				shell = "/bin/zsh"
			} else if bash, err := exec.LookPath("/bin/bash"); err == nil {
				shell = bash
			}
		}
	} else {
		shell = command[0]
		arguments = slices.Clone(command[1:])
	}
	name := filepath.Base(shell)
	if name != "zsh" && name != "bash" && name != "fish" {
		return nil, nil
	}
	dir, err := os.MkdirTemp("", "nativeidea-shell-")
	if err != nil {
		return nil, err
	}
	cleanup := func(err error) (*TerminalIntegration, error) {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	path := filepath.Join(dir, "events")
	if err := unix.Mkfifo(path, 0600); err != nil {
		return cleanup(err)
	}
	env = append(slices.Clone(env), "NATIVEIDEA_TERMINAL_EVENTS="+path)
	command = append([]string{shell}, arguments...)
	write := func(name, body string) error { return os.WriteFile(filepath.Join(dir, name), []byte(body), 0600) }
	switch name {
	case "zsh":
		zdotdir := os.Getenv("ZDOTDIR")
		for _, value := range env {
			if dir, ok := strings.CutPrefix(value, "ZDOTDIR="); ok {
				zdotdir = dir
			}
		}
		env = append(env, "NATIVEIDEA_USER_ZDOTDIR="+zdotdir, "ZDOTDIR="+dir)
		for name, body := range map[string]string{".zshenv": terminalZshEnv, ".zprofile": terminalZshProfile, ".zshrc": terminalZshRC} {
			if err := write(name, body); err != nil {
				return cleanup(err)
			}
		}
		if login {
			command = append(command, "-l")
		}
	case "bash":
		if err := write("bashrc", terminalBashRC); err != nil {
			return cleanup(err)
		}
		loginFlag := "0"
		if login {
			loginFlag = "1"
		}
		env = append(env, "NATIVEIDEA_TERMINAL_LOGIN="+loginFlag)
		command = append(command, "--init-file", filepath.Join(dir, "bashrc"), "-i")
	case "fish":
		if login {
			command = append(command, "-l")
		}
		command = append(command, "--init-command", terminalFishInit)
	}
	// Keeping the write side open avoids EOF between commands. An explicitly
	// nonblocking descriptor lets the Go poller cancel a pending FIFO read.
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return cleanup(err)
	}
	events := os.NewFile(uintptr(fd), path)
	if err := events.SetReadDeadline(time.Time{}); err != nil {
		_ = events.Close()
		return cleanup(err)
	}
	return &TerminalIntegration{Command: command, Env: env, events: events, directory: dir}, nil
}
