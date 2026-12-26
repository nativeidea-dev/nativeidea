package toolchain

import "strings"

// posixLSPHandshakeSnippet is a pure POSIX /bin/sh (macOS sh + Ubuntu dash)
// LSP responder that reads framed Content-Length requests from stdin before
// writing responses so Cloud CI Linux -race never races with broken pipe, and
// cleanly completes initialize -> initialized -> shutdown -> exit.
const posixLSPHandshakeSnippet = `CR=$(printf '\r')
read_frame() {
  CL=0
  while IFS= read -r line; do
    line=${line%"$CR"}
    case "$line" in
      "") break ;;
      [Cc][Oo][Nn][Tt][Ee][Nn][Tt]-[Ll][Ee][Nn][Gg][Tt][Hh]:*)
        CL=$(printf '%s' "${line#*:}" | tr -d ' \r')
        ;;
    esac
  done
  [ "$CL" -gt 0 ] 2>/dev/null || return 1
  dd bs=1 count="$CL" 2>/dev/null
}
if read_frame >/dev/null; then
  BODY='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
  printf "Content-Length: %d\r\n\r\n%s" "${#BODY}" "$BODY"
fi
while MSG=$(read_frame); do
  case "$MSG" in
    *'"shutdown"'*)
      SBODY='{"jsonrpc":"2.0","id":2,"result":null}'
      printf "Content-Length: %d\r\n\r\n%s" "${#SBODY}" "$SBODY"
      ;;
    *'"exit"'*)
      exit 0
      ;;
  esac
done
exit 0`

// posixDAPHandshakeSnippet is a pure POSIX /bin/sh stdio DAP responder that
// reads framed initialize + disconnect requests from stdin cleanly (zero broken pipe).
const posixDAPHandshakeSnippet = `CR=$(printf '\r')
read_frame() {
  CL=0
  while IFS= read -r line; do
    line=${line%"$CR"}
    case "$line" in
      "") break ;;
      [Cc][Oo][Nn][Tt][Ee][Nn][Tt]-[Ll][Ee][Nn][Gg][Tt][Hh]:*)
        CL=$(printf '%s' "${line#*:}" | tr -d ' \r')
        ;;
    esac
  done
  [ "$CL" -gt 0 ] 2>/dev/null || return 1
  dd bs=1 count="$CL" 2>/dev/null
}
if read_frame >/dev/null; then
  BODY='{"seq":1,"type":"response","request_seq":1,"command":"initialize","success":true,"body":{}}'
  printf "Content-Length: %d\r\n\r\n%s" "${#BODY}" "$BODY"
fi
while MSG=$(read_frame); do
  case "$MSG" in
    *'"disconnect"'*)
      DBODY='{"seq":2,"type":"response","request_seq":2,"command":"disconnect","success":true}'
      printf "Content-Length: %d\r\n\r\n%s" "${#DBODY}" "$DBODY"
      exit 0
      ;;
  esac
done
exit 0`

func fmtEscapedSnippet(s string) string {
	return strings.ReplaceAll(s, "%", "%%")
}
