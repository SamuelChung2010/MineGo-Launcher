package crash

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// The lines follow the loaders' own message formats; the mods are made up.
func TestAnalyze(t *testing.T) {
	const fabricError = "[main/ERROR]: Incompatible mods found!\nnet.fabricmc.loader.impl.FormattedException: Some of your mods are incompatible with the game or each other!\n"
	for _, tc := range []struct {
		name, text string
		want       []Cause
	}{
		{"fabric missing", fabricError + "\t - Mod 'Extra' (extra) 1.2+mc1.20 requires version 0.5 or later of sodium, which is missing!",
			[]Cause{{MissingDependency, []string{"Extra 需要 sodium（version 0.5 or later）"}}}},
		{"fabric wrong version", fabricError + "\t - Mod 'Extra' (extra) 1.2 requires version 0.5 or later of mod 'Sodium' (sodium), but only the wrong version is present: 0.4!",
			[]Cause{{MissingDependency, []string{"Extra 需要 Sodium（version 0.5 or later）"}}}},
		{"fabric wrong game", fabricError + "\t - Mod 'Extra' (extra) 1.2 requires version 1.20.1 of 'Minecraft' (minecraft), but only the wrong version is present: 1.21!",
			[]Cause{{ModConflict, []string{"Extra 需要 Minecraft（version 1.20.1）"}}}},
		{"fabric java", fabricError + "\t - Mod 'Extra' (extra) 1.2 requires version 21 or later of 'OpenJDK 64-Bit Server VM' (java), but only the wrong version is present: 17!",
			[]Cause{{JavaVersion, []string{"Extra 需要 Java 21 或更新版本"}}}},
		{"fabric java range", fabricError + "\t - Mod 'Extra' (extra) 1.2 requires any version before 21 of 'OpenJDK' (java), but only the wrong version is present: 25!",
			[]Cause{{JavaVersion, []string{"Extra 需要 Java（any version before 21）"}}}},
		{"fabric breaks", fabricError + "\t - Mod 'A' (a) 1.0 is incompatible with any version of mod 'B' (b), yet a conflicting version is present: 2.0!",
			[]Cause{{ModConflict, []string{"A 与 B 不兼容"}}}},
		{"fabric warning", "[main/WARN]: Warnings were found!\n - Mod 'A' (a) 1.0 recommends any version of b, which is missing!\n - Mod 'A' (a) 1.0 conflicts with any version of c, which is present with the following version: 1!", nil},
		{"fabric words without the error", " - Mod 'A' (a) 1.0 requires any version of b, which is missing!", nil},
		{"forge missing", "Missing or unsupported mandatory dependencies:\n\tMod ID: 'geckolib', Requested by: 'dragons', Expected range: '[4.0,)', Actual version: '[MISSING]'",
			[]Cause{{MissingDependency, []string{"dragons 需要 geckolib（[4.0,)）"}}}},
		{"forge wrong game", "\tMod ID: 'minecraft', Requested by: 'dragons', Expected range: '[1.20.1]', Actual version: '1.21'",
			[]Cause{{ModConflict, []string{"dragons 需要 minecraft（[1.20.1]）"}}}},
		{"forge duplicate", "Found duplicate mods:\n\tMod ID: 'jei' from mod files: jei-1.jar, jei-2.jar]]></log4j:Message>",
			[]Cause{{ModConflict, []string{"jei 重复：jei-1.jar, jei-2.jar"}}}},
		{"old forge", "net.minecraftforge.fml.common.MissingModsException: Mod ic (IC Addon) requires [ic2@[2.8,)]",
			[]Cause{{MissingDependency, []string{"IC Addon 需要 ic2@[2.8,)"}}}},
		{"split package", "java.lang.module.ResolutionException: Modules a.b and c.d export package x.y to module z",
			[]Cause{{ModConflict, []string{"a.b 与 c.d 包含相同的内容"}}}},
		{"class version", "java.lang.UnsupportedClassVersionError: net/minecraft/client/main/Main has been compiled by a more recent version of the Java Runtime (class file version 65.0), this version of the Java Runtime only recognizes class file versions up to 61.0",
			[]Cause{{JavaVersion, []string{"需要 Java 21，当前是 Java 17"}}}},
		{"too new", "java.lang.ClassCastException: class jdk.internal.loader.ClassLoaders$AppClassLoader cannot be cast to class java.net.URLClassLoader",
			[]Cause{{JavaVersion, []string{"需要 Java 8，当前的 Java 太新"}}}},
		{"heap", "Exception in thread \"main\" java.lang.OutOfMemoryError: Java heap space", []Cause{{OutOfMemory, nil}}},
		{"native memory", "# There is insufficient memory for the Java Runtime Environment to continue.", []Cause{{OutOfMemory, nil}}},
		{"reserve", "Error occurred during initialization of VM\nCould not reserve enough space for 8388608KB object heap", []Cause{{OutOfMemory, nil}}},
		{"unknown", "java.lang.NullPointerException: Rendering overlay\n\tat net.minecraft.class_310.method_1523", nil},
		{"ordinary", "[main/INFO]: Loading 120 mods\n[main/INFO]: Stopping!\nplayer: I need more memory, mod missing", nil},
		{"chat", "[Render thread/INFO]: [CHAT] <Steve> java.lang.OutOfMemoryError\n<Steve> says java.lang.OutOfMemoryError: Java heap space\n[CHAT] Mod ID: 'a', Requested by: 'b', Expected range: '1', Actual version: '2'", nil},
		{"logged exception", "  <log4j:Throwable><![CDATA[java.lang.OutOfMemoryError: Java heap space", []Cause{{OutOfMemory, nil}}},
		{"empty", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// As Windows writes it, and twice: nothing is listed twice.
			crlf := strings.ReplaceAll(tc.text, "\n", "\r\n")
			if got := Analyze(tc.text, crlf); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Analyze = %+v\nwant %+v", got, tc.want)
			}
		})
	}
	var many strings.Builder
	for i := range 50 {
		fmt.Fprintf(&many, "Mod ID: 'm%d%s', Requested by: 'x', Expected range: '1', Actual version: '[MISSING]'\n", i, strings.Repeat("长", 500))
	}
	got := Analyze(many.String())
	if len(got) != 1 || len(got[0].Details) != maxDetails || len([]rune(got[0].Details[0])) > maxDetailRunes+1 {
		t.Errorf("details are not bounded: %+v", got)
	}
}

func TestRedact(t *testing.T) {
	const token, refresh = "opaqueToken-1234567890", "M.C507_secretRefreshToken0123456789"
	r := Redactor{
		Credentials: func(s string) string { return strings.NewReplacer(token, hidden, refresh, hidden).Replace(s) },
		Dirs: map[string]string{
			`C:\Users\San Zhang`:             "<home>",
			`C:\Users\San Zhang\games\.mine`: "<game>",
			`/Users/sanzhang`:                "<home>",
			`D:\profiles\张三`:                 "<home>",
			`/`:                              "<root>",
		},
		Names: []string{"San Zhang", "sanzhang", "张三", "SanZhangs-Mac.local", "ab", ""},
	}
	private := []string{"san zhang", "sanzhang", "张三", "wangwu", "li si", "opaquetoken", "secretrefresh", "sampleopaque", "99887766", "san%20zhang", "san+zhang", "%e5%bc%a0", "zhang"}
	for _, text := range []string{
		`C:\Users\San Zhang\games\.mine\mods\a.jar`,
		`c:\users\san zhang\Desktop`,
		`{"dir":"C:\\Users\\San Zhang\\games\\.mine\\mods"}`,
		`C:/Users/San Zhang/games/.mine/logs`,
		`file:///C:/Users/San%20Zhang/games`,
		`/Users/sanzhang/Library/Application Support`,
		`cwd=/Users/sanzhang`,
		`D:\profiles\张三\x`,
		`C:\Users\wangwu\AppData`, `/home/wangwu/.minecraft`, `-Duser.home=/home/wangwu`, `C:\Documents and Settings\Li Si\x`,
		"USERNAME=wangwu\r\nCOMPUTERNAME=WANGWU-PC\r\nUSER=wangwu", "user.name = wangwu",
		`host SanZhangs-Mac.local up`, `owner: sanzhang, group: staff`,
		`--accessToken ` + token + ` --xuid 99887766 --uuid=99887766`,
		`refresh ` + refresh, `API Key: sampleOpaque`,
		`ModLauncher running: args [--username, Player, --uuid, 99887766, --clientId, 99887766, --xuid, 99887766, --userType, msa]`,
		`{\"refresh_token\":\"sampleOpaque0123456789\"}`, `{\\\"accessToken\\\" : \\\"sampleOpaque0123456789\\\"}`,
		`client_secret=sampleOpaque0123456789&x=1`, `Authorization: Bearer sampleOpaque0123456789`,
		`got M.C511_BAY.0.U.-sampleOpaque*012 from login`, `got eyJhbGciOiJIUzI1NiJ9.sampleOpaque0123.sig`,
		`Authorization: Basic sampleOpaque0123`, `{"identityToken":"XBL3.0 x=42;sampleOpaque-private"}`, `{"RpsTicket":"d=sampleOpaque"}`,
		"\"refresh_token\" :\n  \"sampleOpaque\"", `sent "XBL3.0 x=42;sampleOpaque" and Bearer sampleOpaque0123`,
		`-Duser.name=wangwu zhang -Xmx2G`, `-Duser.name=\"wangwu zhang\" -Xmx2G`, "-Duser.name=wangwu zhang\r\nnext",
		`path=%2FUsers%2FSan%20Zhang%2FDocuments`, `u=C%3A%5CUsers%5CSan+Zhang%5Cx`, `%2Fhome%2Fwangwu`, `a=%2Fhome%2Fwangwu%2Fb&c=1`,
		`file:///D:/profiles/%E5%BC%A0%E4%B8%89/x`, `D%3A%5Cprofiles%5C%E5%BC%A0%E4%B8%89`,
		`-Duser.name=wangwu -Xmx2G`,
	} {
		got := r.Redact(text)
		for _, p := range private {
			if strings.Contains(strings.ToLower(got), p) {
				t.Errorf("Redact(%q) = %q still has %q", text, got, p)
			}
		}
	}
	// What helps to find the cause stays.
	for _, text := range []string{
		"[main/INFO]: Loading Minecraft 1.21.4 with Fabric Loader 0.16.10",
		"\tat net.minecraft.client.main.Main.main(Main.java:239) ~[client.jar:?] absolute/path/Users.java",
		"lab cab ab/abc",
		"[main/INFO]: Registered 3 tokens: ok, tokenizer ready",
	} {
		if got := r.Redact(text); got != text {
			t.Errorf("Redact(%q) = %q", text, got)
		}
	}
	if got := r.Redact(`C:\Users\San Zhang\games\.mine\mods\a.jar`); got != `<game>\mods\a.jar` {
		t.Errorf("game path = %q", got)
	}
	if got := r.Redact(`-Duser.name=Li -Xmx2G`); got != `-Duser.name=*** -Xmx2G` {
		t.Errorf("short name = %q", got)
	}
	if got := r.Redact(`/Users/sanzhangs/x sanzhangs`); got != `/Users/***/x sanzhangs` {
		t.Errorf("another user's path = %q", got)
	}
}

func TestLogIsBounded(t *testing.T) {
	l := Log{Head: 100, Tail: 200}
	for i := range 10_000 {
		l.Add(fmt.Sprintf("line %d", i))
		if n := cap(l.head) + cap(l.tail); n > 2000 {
			t.Fatalf("%d bytes held after %d lines", n, i)
		}
	}
	text := l.String()
	if !strings.HasPrefix(text, "line 0\n") || !strings.HasSuffix(text, "\nline 9999\n") || !strings.Contains(text, "中间省略") || len(text) > 400 {
		t.Errorf("log = %q", text)
	}
	for line := range strings.Lines(text) {
		if line != "\n" && !strings.HasPrefix(line, "line ") && !strings.Contains(line, "省略") {
			t.Errorf("partial line %q", line)
		}
	}
	l = Log{Head: 100, Tail: 200}
	l.Add("only")
	l.Add(strings.Repeat("x", 1000)) // longer than everything
	l.Add("last")
	if text := l.String(); !strings.HasPrefix(text, "only\n") || !strings.HasSuffix(text, "last\n") || len(text) > 400 {
		t.Errorf("log = %q", text)
	}
}

// A secret cut in half would escape the redaction.
func TestShortenDropsPartialLines(t *testing.T) {
	got := Shorten([]byte("a\n--accessToken abc"), []byte("def\nz\n"), 100)
	if strings.Contains(got, "abc") || strings.Contains(got, "def") || !strings.HasPrefix(got, "a\n") || !strings.HasSuffix(got, "z\n") {
		t.Errorf("Shorten = %q", got)
	}
	if got := Shorten([]byte("secret"), []byte("secret"), 100); strings.Contains(got, "secret") {
		t.Errorf("one long line: %q", got)
	}
}
