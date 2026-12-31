package workspace

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

const (
	maxDecompileOutputBytes = 2 << 20
	// MaxJarEntryReadBytes is the hard uncompressed size limit (4 MiB) for reading JAR/ZIP entries.
	MaxJarEntryReadBytes = 4 << 20
	maxJarEntryReadBytes = MaxJarEntryReadBytes
)

// ErrJarEntryTooLarge is returned when a JAR/ZIP entry exceeds MaxJarEntryReadBytes.
var ErrJarEntryTooLarge = errors.New("jar entry exceeds maximum allowed size")

// IsSafeJarEntryName validates that rawName is a strict relative forward-slash ZIP entry path.
// It rejects leading '/', Windows drive prefixes (e.g. "C:/..."), backslashes, NUL bytes,
// jar separator sequences ("!/"), empty segments, "." and ".." segments.
func IsSafeJarEntryName(rawName string) bool {
	if rawName == "" ||
		strings.HasPrefix(rawName, "/") ||
		strings.Contains(rawName, "!/") ||
		strings.ContainsRune(rawName, '\x00') ||
		strings.ContainsRune(rawName, '\\') {
		return false
	}
	if len(rawName) >= 2 && rawName[1] == ':' &&
		((rawName[0] >= 'A' && rawName[0] <= 'Z') || (rawName[0] >= 'a' && rawName[0] <= 'z')) {
		return false
	}
	for _, seg := range strings.Split(rawName, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// DecompileJavaClass produces a read-only decompiled representation of a compiled .class file.
// When trusted is true and a JDK with `javap` is available, it runs `javap -c -p <classPath>`.
// Otherwise (or when javap is unavailable), it falls back to a safe pure-Go bytecode classfile
// header & signature decompiler without executing any external process.
func DecompileJavaClass(ctx context.Context, jdkHome, classPath string, trusted bool) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(classPath) == "" {
		return "", errors.New("class file path is empty")
	}
	if trusted {
		if javapBin, err := JavaToolExecutable(jdkHome, "javap"); err == nil {
			runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			cmd := procutil.CommandContext(runCtx, javapBin, "-c", "-p", classPath)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &decompileLimitedBuffer{buf: &stdout, limit: maxDecompileOutputBytes}
			cmd.Stderr = &decompileLimitedBuffer{buf: &stderr, limit: 64 << 10}
			if runErr := cmd.Run(); runErr == nil && stdout.Len() > 0 {
				return FormatDecompiledJavaClass(classPath, stdout.String()), nil
			}
		}
	}

	data, err := os.ReadFile(classPath)
	if err != nil {
		return "", err
	}
	return InspectJavaClassBinary(data, filepath.Base(classPath))
}

// FormatDecompiledJavaClass formats raw `javap -c -p` output into a clean read-only decompiled view.
func FormatDecompiledJavaClass(classPath, javapOutput string) string {
	name := filepath.Base(classPath)
	body := strings.ReplaceAll(javapOutput, "\r\n", "\n")
	body = strings.TrimSpace(body)
	var b strings.Builder
	b.WriteString("// Decompiled .class file (read-only view via javap -c -p)\n")
	b.WriteString("// Source: " + name + "\n\n")
	b.WriteString(body)
	b.WriteByte('\n')
	return b.String()
}

// InspectJavaClassBinary parses a JVM .class binary (magic 0xCAFEBABE) purely in Go
// and formats a clean read-only Java-like class summary (version, class name, superclass,
// interfaces, fields, and methods) when `javap` is unavailable or project is untrusted.
func InspectJavaClassBinary(data []byte, filename string) (string, error) {
	if len(data) < 10 {
		return "", errors.New("file is too small to be a valid JVM class file")
	}
	magic := binary.BigEndian.Uint32(data[0:4])
	if magic != 0xCAFEBABE {
		return "", fmt.Errorf("invalid JVM class magic 0x%08x", magic)
	}
	minor := binary.BigEndian.Uint16(data[4:6])
	major := binary.BigEndian.Uint16(data[6:8])
	cpCount := int(binary.BigEndian.Uint16(data[8:10]))

	utf8Pool := make(map[int]string)
	classNameIdx := make(map[int]int)
	pos := 10
	for i := 1; i < cpCount; i++ {
		if pos >= len(data) {
			break
		}
		tag := data[pos]
		pos++
		switch tag {
		case 1: // CONSTANT_Utf8
			if pos+2 > len(data) {
				pos = len(data)
				break
			}
			length := int(binary.BigEndian.Uint16(data[pos : pos+2]))
			pos += 2
			if pos+length > len(data) {
				pos = len(data)
				break
			}
			utf8Pool[i] = string(data[pos : pos+length])
			pos += length
		case 7: // CONSTANT_Class
			if pos+2 <= len(data) {
				classNameIdx[i] = int(binary.BigEndian.Uint16(data[pos : pos+2]))
			}
			pos += 2
		case 8, 16, 19, 20: // String, MethodType, Module, Package
			pos += 2
		case 3, 4, 9, 10, 11, 12, 17, 18: // Integer, Float, Fieldref, Methodref, InterfaceMethodref, NameAndType, Dynamic, InvokeDynamic
			pos += 4
		case 5, 6: // Long, Double (consume 2 constant pool slots)
			pos += 8
			i++
		case 15: // MethodHandle
			pos += 3
		default:
			pos = len(data)
		}
	}

	resolveClass := func(idx int) string {
		if nameIdx, ok := classNameIdx[idx]; ok {
			return strings.ReplaceAll(utf8Pool[nameIdx], "/", ".")
		}
		return ""
	}

	var accessFlags uint16
	var thisClass, superClass string
	var interfaces, fields, methods []string

	if pos+6 <= len(data) {
		accessFlags = binary.BigEndian.Uint16(data[pos : pos+2])
		thisClass = resolveClass(int(binary.BigEndian.Uint16(data[pos+2 : pos+4])))
		superClass = resolveClass(int(binary.BigEndian.Uint16(data[pos+4 : pos+6])))
		pos += 6
	}
	if pos+2 <= len(data) {
		ifaceCount := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		pos += 2
		for range ifaceCount {
			if pos+2 > len(data) {
				break
			}
			if name := resolveClass(int(binary.BigEndian.Uint16(data[pos : pos+2]))); name != "" {
				interfaces = append(interfaces, name)
			}
			pos += 2
		}
	}
	readMembers := func(isMethod bool) []string {
		if pos+2 > len(data) {
			return nil
		}
		count := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		pos += 2
		var out []string
		for range count {
			if pos+8 > len(data) {
				break
			}
			flags := binary.BigEndian.Uint16(data[pos : pos+2])
			name := utf8Pool[int(binary.BigEndian.Uint16(data[pos+2:pos+4]))]
			desc := utf8Pool[int(binary.BigEndian.Uint16(data[pos+4:pos+6]))]
			attrCount := int(binary.BigEndian.Uint16(data[pos+6 : pos+8]))
			pos += 8
			for range attrCount {
				if pos+6 > len(data) {
					pos = len(data)
					break
				}
				attrLen := int(binary.BigEndian.Uint32(data[pos+2 : pos+6]))
				pos += 6 + attrLen
			}
			if name == "" {
				continue
			}
			mods := formatJVMAccessFlags(flags, isMethod, false)
			if isMethod {
				out = append(out, strings.TrimSpace(mods+" "+name+" "+desc+";"))
			} else {
				out = append(out, strings.TrimSpace(mods+" "+desc+" "+name+";"))
			}
		}
		return out
	}
	fields = readMembers(false)
	methods = readMembers(true)

	var b strings.Builder
	b.WriteString(fmt.Sprintf("// Decompiled .class file (bytecode version %d.%d — %s)\n", major, minor, jvmReleaseLabel(major)))
	b.WriteString("// Source: " + filename + " (read-only view)\n\n")
	if thisClass != "" {
		if dot := strings.LastIndexByte(thisClass, '.'); dot > 0 {
			b.WriteString("package " + thisClass[:dot] + ";\n\n")
		}
	}
	kind := "class"
	if accessFlags&0x0200 != 0 {
		kind = "interface"
	} else if accessFlags&0x4000 != 0 {
		kind = "enum"
	}
	header := strings.TrimSpace(formatJVMAccessFlags(accessFlags, false, true) + " " + kind + " " + simpleTypeName(thisClass))
	if superClass != "" && superClass != "java.lang.Object" && kind == "class" {
		header += " extends " + superClass
	}
	if len(interfaces) > 0 {
		kw := " implements "
		if kind == "interface" {
			kw = " extends "
		}
		header += kw + strings.Join(interfaces, ", ")
	}
	b.WriteString(header + " {\n")
	for _, f := range fields {
		b.WriteString("    " + f + "\n")
	}
	if len(fields) > 0 && len(methods) > 0 {
		b.WriteByte('\n')
	}
	for _, m := range methods {
		b.WriteString("    " + m + "\n")
	}
	b.WriteString("}\n")
	return b.String(), nil
}

func jvmReleaseLabel(major uint16) string {
	if major >= 45 {
		release := int(major) - 44
		if release <= 8 {
			return fmt.Sprintf("Java 1.%d", release)
		}
		return fmt.Sprintf("Java %d", release)
	}
	return fmt.Sprintf("JVM %d", major)
}

func formatJVMAccessFlags(flags uint16, isMethod, isClass bool) string {
	var parts []string
	if flags&0x0001 != 0 {
		parts = append(parts, "public")
	} else if flags&0x0002 != 0 {
		parts = append(parts, "private")
	} else if flags&0x0004 != 0 {
		parts = append(parts, "protected")
	}
	if !isClass && flags&0x0008 != 0 {
		parts = append(parts, "static")
	}
	if flags&0x0400 != 0 && flags&0x0200 == 0 {
		parts = append(parts, "abstract")
	}
	if flags&0x0010 != 0 && flags&0x4000 == 0 {
		parts = append(parts, "final")
	}
	if isMethod && flags&0x0020 != 0 {
		parts = append(parts, "synchronized")
	}
	if isMethod && flags&0x0100 != 0 {
		parts = append(parts, "native")
	}
	return strings.Join(parts, " ")
}

type decompileLimitedBuffer struct {
	buf   *bytes.Buffer
	limit int
}

func (l *decompileLimitedBuffer) Write(p []byte) (int, error) {
	rem := l.limit - l.buf.Len()
	if rem <= 0 {
		return len(p), nil
	}
	if len(p) > rem {
		p = p[:rem]
	}
	_, _ = l.buf.Write(p)
	return len(p), nil
}

// LocateDependencySourcesJar returns the matching *-sources.jar sibling of jarPath if it exists.
func LocateDependencySourcesJar(jarPath string) string {
	jarPath = strings.TrimSpace(jarPath)
	if jarPath == "" || !strings.HasSuffix(strings.ToLower(jarPath), ".jar") {
		return ""
	}
	if strings.HasSuffix(strings.ToLower(jarPath), "-sources.jar") {
		if info, err := os.Stat(jarPath); err == nil && !info.IsDir() {
			return jarPath
		}
		return ""
	}
	base := jarPath[:len(jarPath)-4] + "-sources.jar"
	if info, err := os.Stat(base); err == nil && !info.IsDir() {
		return base
	}
	// Check Gradle cache sibling hash directory: <version>/<hash>/<artifact>-<version>-sources.jar
	hashDir := filepath.Dir(jarPath)
	versionDir := filepath.Dir(hashDir)
	sourcesName := filepath.Base(base)
	if entries, err := os.ReadDir(versionDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			cand := filepath.Join(versionDir, entry.Name(), sourcesName)
			if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() {
				return cand
			}
		}
	}
	return ""
}

// ListJarEntries lists sorted non-directory entry paths inside a .jar archive.
func ListJarEntries(jarPath string, limit int) ([]string, error) {
	r, err := zip.OpenReader(jarPath)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if limit <= 0 {
		limit = 500
	}
	var out []string
	for _, f := range r.File {
		if f.FileInfo().IsDir() || !IsSafeJarEntryName(f.Name) {
			continue
		}
		if strings.HasPrefix(f.Name, "META-INF/") {
			continue
		}
		out = append(out, f.Name)
		if len(out) >= limit {
			break
		}
	}
	slices.Sort(out)
	return out, nil
}

// ReadJarEntry reads a single validated relative entry from a .jar/.zip archive.
// Entries exceeding MaxJarEntryReadBytes (4 MiB) return ErrJarEntryTooLarge.
func ReadJarEntry(jarPath, entryName string) ([]byte, error) {
	if !IsSafeJarEntryName(entryName) {
		return nil, fmt.Errorf("invalid jar entry path %q", entryName)
	}
	r, err := zip.OpenReader(jarPath)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	for _, f := range r.File {
		if f.FileInfo().IsDir() || !IsSafeJarEntryName(f.Name) {
			continue
		}
		if f.Name != entryName {
			continue
		}
		if f.UncompressedSize64 > maxJarEntryReadBytes {
			return nil, fmt.Errorf("%w: %s (%d bytes > %d)", ErrJarEntryTooLarge, entryName, f.UncompressedSize64, maxJarEntryReadBytes)
		}
		rc, openErr := f.Open()
		if openErr != nil {
			return nil, openErr
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, maxJarEntryReadBytes+1))
		_ = rc.Close()
		if readErr != nil {
			return nil, readErr
		}
		if len(data) > maxJarEntryReadBytes {
			return nil, fmt.Errorf("%w: %s (> %d bytes)", ErrJarEntryTooLarge, entryName, maxJarEntryReadBytes)
		}
		return data, nil
	}
	return nil, os.ErrNotExist
}
