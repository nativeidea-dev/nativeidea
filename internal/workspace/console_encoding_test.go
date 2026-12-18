package workspace

import (
	"strings"
	"testing"
)

func TestDecodeConsoleOutput(t *testing.T) {
	tests := []struct {
		name, encoding, want string
	}{
		{"utf8", "UTF-8", "hello 中文 😀"},
		{"latin1", "ISO-8859-1", "café"},
		{"gbk", "GBK", "中文"},
		{"utf16le", "UTF-16LE", "hello 😀"},
		{"utf16be", "UTF-16BE", "hello 😀"},
		{"windows1251", "windows-1251", "Привет"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var encoded []byte
			if test.encoding == "UTF-8" {
				encoded = []byte(test.want)
			} else {
				codec := consoleEncoding(test.encoding)
				var err error
				encoded, err = codec.NewEncoder().Bytes([]byte(test.want))
				if err != nil {
					t.Fatal(err)
				}
			}
			if test.encoding == "UTF-16LE" {
				encoded = append([]byte{0xff, 0xfe}, encoded...)
			}
			if test.encoding == "UTF-16BE" {
				encoded = append([]byte{0xfe, 0xff}, encoded...)
			}
			got, err := DecodeConsoleOutput(encoded, test.encoding)
			if err != nil || got != test.want {
				t.Fatalf("DecodeConsoleOutput() = %q, %v, want %q", got, err, test.want)
			}
		})
	}
}

func TestConsoleOutputBoundaryKeepsEncodedCharactersTogether(t *testing.T) {
	utf8Bytes := []byte("before 😀")
	if got := ConsoleOutputBoundary(utf8Bytes[:len(utf8Bytes)-1], "UTF-8"); got != len("before ") {
		t.Fatalf("UTF-8 boundary = %d, want %d", got, len("before "))
	}
	utf16, err := EncodeGitPatch("A😀", "UTF-16LE")
	if err != nil {
		t.Fatal(err)
	}
	for size := len(utf16) - 1; size > 0; size-- {
		boundary := ConsoleOutputBoundary(utf16[:size], "UTF-16LE")
		if boundary < 0 || boundary > size {
			t.Fatalf("boundary %d is outside input size %d", boundary, size)
		}
		if boundary > 0 {
			if _, err := DecodeConsoleOutput(utf16[:boundary], "UTF-16LE"); err != nil {
				t.Fatalf("boundary split an encoded character at size %d: %v", size, err)
			}
		}
	}
}

func TestConsoleOutputStreamingKeepsEncodedCharactersTogether(t *testing.T) {
	tests := []struct {
		encoding string
		text     string
	}{
		{"UTF-8", "hello 中文 😀"},
		{"UTF-16LE", "hello 😀"},
		{"UTF-16BE", "hello 😀"},
		{"GBK", "中文"},
		{"GB18030", "中文𠀀"},
		{"Big5", "中文"},
		{"Shift_JIS", "日本語"},
		{"EUC-JP", "日本語"},
		{"EUC-KR", "한국어"},
		{"ISO-8859-1", "café"},
		{"windows-1250", "Příliš"},
		{"windows-1251", "Привет"},
		{"windows-1252", "café"},
		{"KOI8-R", "Привет"},
	}
	for _, test := range tests {
		t.Run(test.encoding, func(t *testing.T) {
			encoded := []byte(test.text)
			if test.encoding != "UTF-8" {
				var err error
				encoded, err = consoleEncoding(test.encoding).NewEncoder().Bytes(encoded)
				if err != nil {
					t.Fatal(err)
				}
			}
			var output goTaskOutput
			var decoded strings.Builder
			output.encodingName = test.encoding
			output.report = func(event GoEvent) { decoded.WriteString(event.Output) }
			for _, value := range encoded {
				if written, err := output.Write([]byte{value}); err != nil || written != 1 {
					t.Fatalf("Write() = %d, %v", written, err)
				}
			}
			output.flush()
			if got := decoded.String(); got != test.text {
				t.Fatalf("streamed output = %q, want %q", got, test.text)
			}
		})
	}
	if got := ConsoleOutputBoundary([]byte("plain text"), "windows-1252"); got != len("plain text") {
		t.Fatalf("single-byte encoding boundary = %d, want %d", got, len("plain text"))
	}
}

func TestWindowsCodePageFallbackMapping(t *testing.T) {
	tests := []struct {
		name            string
		consoleOutputCP uint32
		acp             uint32
		want            string
	}{
		{"gui-no-console-zh-CN", 0, 936, "GB18030"},
		{"gui-no-console-zh-TW", 0, 950, "Big5"},
		{"gui-no-console-ja-JP", 0, 932, "Shift_JIS"},
		{"gui-no-console-ko-KR", 0, 949, "EUC-KR"},
		{"gui-no-console-en-US", 0, 1252, "windows-1252"},
		{"gui-no-console-ru-RU", 0, 1251, "windows-1251"},
		{"console-cp-utf8-wins", 65001, 936, "UTF-8"},
		{"console-cp-gb18030", 54936, 1252, "GB18030"},
		{"zero-both", 0, 0, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveWindowsCodePage(tc.consoleOutputCP, tc.acp); got != tc.want {
				t.Fatalf("ResolveWindowsCodePage(%d, %d) = %q, want %q", tc.consoleOutputCP, tc.acp, got, tc.want)
			}
		})
	}

	if got := LocaleFallbackConsoleEncoding("zh_CN.GBK", "", ""); got != "GB18030" {
		t.Fatalf("LocaleFallbackConsoleEncoding(zh_CN.GBK) = %q, want GB18030", got)
	}
	if got := LocaleFallbackConsoleEncoding("", "en_US.UTF-8", ""); got != "" {
		t.Fatalf("LocaleFallbackConsoleEncoding(en_US.UTF-8) = %q, want empty", got)
	}
}

func TestConsoleStreamDecoderWindowsGBKAndMultibyteFallback(t *testing.T) {
	const gbkMessage = "D:\\git\\sample\\sample-starter\\src\\main\\java\\com\\sample\\starter\\SampleApplication.java:3: 错误: 程序包com.example.sample.common.kafka不存在\r\n"
	gbkBytes, err := consoleEncoding("GB18030").NewEncoder().Bytes([]byte(gbkMessage))
	if err != nil {
		t.Fatal(err)
	}

	// 1. Whole-line decoding under CP936/GB18030 fallback.
	if got := DecodeConsoleLineWithFallback(gbkBytes, "UTF-8", "GB18030"); got != gbkMessage {
		t.Fatalf("whole-line GBK decode = %q, want %q", got, gbkMessage)
	}
	if strings.ContainsRune(DecodeConsoleLineWithFallback(gbkBytes, "UTF-8", "GB18030"), '\uFFFD') {
		t.Fatal("whole-line GBK decode produced U+FFFD replacement characters")
	}

	// 2. Streaming 7-byte chunks splitting right across 2-byte GBK characters.
	var streamed strings.Builder
	dec := NewConsoleStreamDecoderWithFallback("UTF-8", "GB18030", func(s string) {
		streamed.WriteString(s)
	})
	for i := 0; i < len(gbkBytes); i += 7 {
		end := min(i+7, len(gbkBytes))
		if _, err := dec.Write(gbkBytes[i:end]); err != nil {
			t.Fatal(err)
		}
	}
	dec.Flush()
	if got := streamed.String(); got != gbkMessage {
		t.Fatalf("7-byte chunked GBK decode = %q, want %q", got, gbkMessage)
	}
	if strings.ContainsRune(streamed.String(), '\uFFFD') {
		t.Fatal("chunked GBK decode produced U+FFFD replacement characters")
	}

	// 3. Valid UTF-8 split mid-3-byte rune across 5-byte chunks under CP936 fallback passes untouched.
	const utf8Message = "编译完成: 程序包 com.example.sample.starter 启动成功 😀\n第二行日志\n"
	utf8Raw := []byte(utf8Message)
	streamed.Reset()
	decUTF8 := NewConsoleStreamDecoderWithFallback("UTF-8", "GB18030", func(s string) {
		streamed.WriteString(s)
	})
	for i := 0; i < len(utf8Raw); i += 5 {
		end := min(i+5, len(utf8Raw))
		if _, err := decUTF8.Write(utf8Raw[i:end]); err != nil {
			t.Fatal(err)
		}
	}
	decUTF8.Flush()
	if got := streamed.String(); got != utf8Message {
		t.Fatalf("5-byte chunked UTF-8 decode under GB18030 fallback = %q, want %q", got, utf8Message)
	}

	// 4. Big5 (CP950), Shift_JIS (CP932), Windows-1252 (CP1252) fallback decoding in small chunks.
	cases := []struct {
		name     string
		cp       uint32
		message  string
		chunkLen int
	}{
		{"big5-cp950", 950, "錯誤: 找不到符號 com.example.sample.Test\r\n", 3},
		{"shiftjis-cp932", 932, "エラー: パッケージが存在しません\r\n", 5},
		{"win1252-cp1252", 1252, "Erreur: café résumé naïve\r\n", 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			encName := ResolveWindowsCodePage(0, tc.cp)
			raw, encErr := consoleEncoding(encName).NewEncoder().Bytes([]byte(tc.message))
			if encErr != nil {
				t.Fatal(encErr)
			}
			var out strings.Builder
			d := NewConsoleStreamDecoderWithFallback("UTF-8", encName, func(s string) { out.WriteString(s) })
			for i := 0; i < len(raw); i += tc.chunkLen {
				end := min(i+tc.chunkLen, len(raw))
				_, _ = d.Write(raw[i:end])
			}
			d.Flush()
			if got := out.String(); got != tc.message {
				t.Fatalf("%s streamed decode = %q, want %q", tc.name, got, tc.message)
			}
		})
	}
}
