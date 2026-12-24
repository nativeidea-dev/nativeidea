package icons

import (
	"path/filepath"
	"regexp"
	"strings"
)

// File selects the built-in icon using the release’s name and extension rules.
func File(path string) Name {
	name := strings.ToLower(filepath.Base(path))
	if icon := namedFiles[name]; icon != "" {
		return icon
	}
	for _, pattern := range fileNamePatterns {
		if pattern.match.MatchString(name) {
			return pattern.icon
		}
	}
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 {
		return FileText
	}
	if previous := strings.LastIndexByte(name[:dot], '.'); previous > 0 {
		if icon := fileExtensions[name[previous+1:]]; icon != "" {
			return icon
		}
	}
	extension := name[dot+1:]
	if icon := fileExtensions[extension]; icon != "" {
		return icon
	}
	switch extension {
	case "nim", "wit", "wat", "sol", "v", "sv":
		return FileCode
	}
	return Name("expui/fileTypes/unknown")
}

type fileIconGroup struct {
	icon  Name
	names string
}

func fileIconTable(groups []fileIconGroup) map[string]Name {
	out := make(map[string]Name)
	for _, group := range groups {
		for _, key := range strings.Fields(group.names) {
			out[key] = group.icon
		}
	}
	return out
}

var namedFiles = fileIconTable([]fileIconGroup{
	{"expui/fileTypes/docker", "dockerfile containerfile"},
	{"expui/fileTypes/makefile", "makefile gnumakefile bsdmakefile makefile.am makefile.in kbuild"},
	{"nativeidea/fileTypes/cmake", "cmakelists.txt cmakecache.txt"},
	{"expui/fileTypes/perl", "makefile.pl build.pl cpanfile"},
	{"expui/fileTypes/gitignore", ".gitattributes .gitmodules .gitconfig .git-blame-ignore-revs .mailmap .worktreeinclude"},
	{"expui/fileTypes/ignored", ".gitignore .gitignore_global .dockerignore .npmignore .prettierignore .eslintignore .stylelintignore .hgignore .ignore .rgignore .fdignore .helmignore .vscodeignore .gcloudignore .slugignore .cfignore .bzrignore .containerignore"},
	{"expui/fileTypes/config", ".editorconfig justfile procfile .npmrc .nvmrc .yarnrc .node-version .python-version .ruby-version .tool-versions .browserslistrc .pypirc .flake8 .pylintrc pylintrc setup.cfg tox.ini pytest.ini mypy.ini .coveragerc .hgrc hgrc credentials .jshintrc .gemrc .clang-format .clang-tidy .clangd .watchmanconfig .arcconfig"},
	{"nativeidea/fileTypes/npm", "package.json"},
	{"nativeidea/fileTypes/lock", "package-lock.json npm-shrinkwrap.json pnpm-lock.yaml bun.lockb deno.lock go.sum go.work.sum package.resolved"},
	{"expui/fileTypes/cargo", "cargo.toml"},
	{"expui/fileTypes/cargoLock", "cargo.lock"},
	{"nativeidea/fileTypes/goMod", "go.mod"},
	{"nativeidea/fileTypes/goWork", "go.work"},
	{"expui/fileTypes/pyprojectToml", "pyproject.toml"},
	{"expui/fileTypes/pipenv", "pipfile"},
	{"expui/fileTypes/python", "sconstruct sconscript"},
	{"nativeidea/fileTypes/ruby", "gemfile rakefile podfile vagrantfile brewfile guardfile fastfile appfile capfile dangerfile steepfile .irbrc .pryrc"},
	{"expui/fileTypes/shell", ".bashrc .bash_profile .bash_login .bash_logout .bash_aliases .profile .zshrc .zshenv .zprofile .zlogin .zlogout .kshrc pkgbuild apkbuild .envrc"},
	{"nativeidea/fileTypes/dotenv", ".flaskenv"},
	{"expui/fileTypes/gradle", "gradlew"},
	{"expui/fileTypes/maven", "pom.xml mvnw"},
	{"expui/fileTypes/jenkins", "jenkinsfile"},
	{"expui/fileTypes/bazel", "build workspace .bazelrc .bazelversion"},
	{"expui/fileTypes/terraform", ".terraformrc terraform.rc"},
	{"nativeidea/fileTypes/clojure", "deps.edn project.clj bb.edn"},
	{"nativeidea/fileTypes/erlang", "rebar.config sys.config"},
	{"nativeidea/fileTypes/r", ".rprofile"},
	{"nativeidea/fileTypes/lua", ".luacheckrc"},
	{"expui/fileTypes/yaml", "citation.cff"},
	{"expui/endpoints/openapi", "openapi.yaml openapi.yml openapi.json swagger.yaml swagger.yml swagger.json"},
	{"expui/fileTypes/manifest", "manifest.mf"},
	{"nativeidea/fileTypes/readme", "readme readme.txt"},
	{"expui/fileTypes/text", "authors notice codeowners contributors changelog"},
})

var fileExtensions = fileIconTable([]fileIconGroup{
	{"expui/fileTypes/python", "py pyi pyw pyx pxd"},
	{"expui/fileTypes/jupyter", "ipynb"},
	{"expui/fileTypes/javaScript", "js mjs cjs"},
	{"nativeidea/fileTypes/jsx", "jsx"},
	{"expui/fileTypes/typeScript", "ts mts cts"},
	{"nativeidea/fileTypes/tsx", "tsx"},
	{"expui/fileTypes/vue", "vue"},
	{"nativeidea/fileTypes/svelte", "svelte"},
	{"nativeidea/fileTypes/jsp", "jsp jspx jspf jsph tag tagf tagx"},
	{"nativeidea/fileTypes/freemarker", "ftl ftlh ftlx"},
	{"expui/fileTypes/astro", "astro"},
	{"expui/fileTypes/json", "json jsonc json5 jsonl ndjson geojson topojson webmanifest har avsc code-workspace code-snippets map"},
	{"expui/fileTypes/markdown", "md mdx markdown mdown mkd mkdn mdwn ronn workbook"},
	{"nativeidea/fileTypes/word", "doc docx rtf odt"},
	{"nativeidea/fileTypes/pdf", "pdf"},
	{"expui/fileTypes/rst", "rst"},
	{"expui/fileTypes/yaml", "yaml yml"},
	{"expui/fileTypes/toml", "toml"},
	{"expui/fileTypes/text", "txt text"},
	{"nativeidea/fileTypes/log", "log"},
	{"expui/fileTypes/csv", "csv tsv"},
	{"expui/fileTypes/html", "html htm shtml html.tmpl djhtml"},
	{"expui/fileTypes/xhtml", "xhtml"},
	{"expui/fileTypes/css", "css pcss postcss"},
	{"nativeidea/fileTypes/less", "less"},
	{"nativeidea/fileTypes/sass", "sass"},
	{"nativeidea/fileTypes/scss", "scss"},
	{"expui/fileTypes/xml", "xml xsl xslt plist csproj fsproj vbproj props targets nuspec xaml axaml resx wsdl fxml iml jnlp rss atom xliff xlf storyboard xib tld pom"},
	{"expui/fileTypes/xsd", "xsd"},
	{"expui/fileTypes/shell", "sh bash zsh ksh ash dash bats fish command"},
	{"nativeidea/fileTypes/powershell", "ps1 psm1 psd1 pssc psrc"},
	{"expui/fileTypes/microsoftWindows", "bat cmd exe"},
	{"expui/fileTypes/sql", "sql ddl dml psql pgsql mysql"},
	{"expui/fileTypes/graphql", "graphql graphqls gql"},
	{"expui/fileTypes/protoFile", "proto"},
	{"expui/fileTypes/image", "png jpg jpeg gif svg webp ico icns bmp tif tiff avif"},
	{"expui/fileTypes/archive", "zip tar gz tgz bz2 xz zst 7z rar jar war whl egg"},
	{"expui/fileTypes/config", "ini cfg conf cnf inf reg url desktop service socket timer config"},
	{"nativeidea/fileTypes/dotenv", "env"},
	{"nativeidea/fileTypes/lock", "lock lockb"},
	{"expui/fileTypes/ignored", "dockerignore gitignore"},
	{"expui/fileTypes/properties", "properties prefs"},
	{"expui/fileTypes/font", "ttf otf woff woff2"},
	{"expui/fileTypes/patch", "patch diff rej"},
	{"expui/fileTypes/java", "java"},
	{"expui/fileTypes/kotlin", "kt"},
	{"expui/fileTypes/kotlinScript", "kts"},
	{"expui/fileTypes/groovy", "groovy gvy gy gsh"},
	{"expui/fileTypes/gradle", "gradle"},
	{"expui/fileTypes/kotlinGradleScript", "gradle.kts"},
	{"expui/language/scala", "scala sc sbt mill"},
	{"expui/language/php", "php phtml php3 php4 php5 phps phpt"},
	{"expui/fileTypes/perl", "pl pm pod psgi cgi"},
	{"expui/fileTypes/c", "c"},
	{"expui/fileTypes/h", "h hpp hh hxx h++"},
	{"expui/fileTypes/cpp", "cpp cc cxx c++ ipp tpp inl ixx cppm ino"},
	{"nativeidea/fileTypes/objectiveC", "m"},
	{"nativeidea/fileTypes/objectiveCpp", "mm"},
	{"expui/fileTypes/Csharp", "cs csx"},
	{"nativeidea/fileTypes/fsharp", "fs fsi fsx"},
	{"expui/fileTypes/swiftLang", "swift swiftinterface"},
	{"nativeidea/fileTypes/go", "go gotmpl tmpl"},
	{"expui/fileTypes/rust", "rs"},
	{"nativeidea/fileTypes/ruby", "rb rake gemspec ru rbi jbuilder podspec erb rhtml"},
	{"nativeidea/fileTypes/lua", "lua luau rockspec"},
	{"nativeidea/fileTypes/zig", "zig zon"},
	{"nativeidea/fileTypes/gdscript", "gd"},
	{"nativeidea/fileTypes/godot", "tscn tres godot import"},
	{"nativeidea/fileTypes/gdshader", "gdshader gdshaderinc"},
	{"nativeidea/fileTypes/asciidoc", "adoc asciidoc"},
	{"nativeidea/fileTypes/typst", "typ"},
	{"nativeidea/fileTypes/d", "d di"},
	{"nativeidea/fileTypes/gherkin", "feature"},
	{"nativeidea/fileTypes/prisma", "prisma"},
	{"nativeidea/fileTypes/slint", "slint"},
	{"nativeidea/fileTypes/dart", "dart"},
	{"nativeidea/fileTypes/elixir", "ex exs"},
	{"nativeidea/fileTypes/erlang", "erl hrl escript app.src"},
	{"nativeidea/fileTypes/haskell", "hs lhs hs-boot hsig"},
	{"nativeidea/fileTypes/ocaml", "ml mli mll mly"},
	{"nativeidea/fileTypes/clojure", "clj cljs cljc cljd edn bb"},
	{"nativeidea/fileTypes/julia", "jl"},
	{"nativeidea/fileTypes/r", "r rprofile"},
	{"nativeidea/fileTypes/nix", "nix"},
	{"nativeidea/fileTypes/latex", "tex ltx sty cls dtx ins bbx cbx bib"},
	{"expui/fileTypes/docker", "dockerfile containerfile"},
	{"expui/fileTypes/makefile", "mk mak make"},
	{"nativeidea/fileTypes/cmake", "cmake"},
	{"expui/fileTypes/bazel", "bazel bzl"},
	{"expui/fileTypes/terraform", "tf tofu tfvars tftest.hcl"},
	{"expui/fileTypes/hashiCorp", "hcl nomad pkr.hcl"},
	{"expui/fileTypes/http", "http rest"},
	{"expui/fileTypes/regexp", "regexp"},
	{"expui/fileTypes/idl", "idl"},
	{"expui/fileTypes/binaryData", "class bin dat so dylib dll o a wasm pyc"},
})

var fileNamePatterns = []struct {
	match *regexp.Regexp
	icon  Name
}{
	{regexp.MustCompile(`^(dockerfile|containerfile)[.-]`), "expui/fileTypes/docker"},
	{regexp.MustCompile(`^.*compose.*\.ya?ml$`), "expui/fileTypes/docker"},
	{regexp.MustCompile(`^(openapi|swagger)[.-].*\.(ya?ml|json)$`), "expui/endpoints/openapi"},
	{regexp.MustCompile(`^\.env(\.|$)`), "nativeidea/fileTypes/dotenv"},
	{regexp.MustCompile(`^(licen[cs]e|copying)(-[\w.-]+|\.(md|txt|rst))?$`), "nativeidea/fileTypes/license"},
	{regexp.MustCompile(`^requirements([.-][\w.-]*)?\.(txt|in)$`), "expui/fileTypes/requirements"},
	{regexp.MustCompile(`^(ts|js)config(\.[\w-]+)?\.json$`), "expui/fileTypes/config"},
	{regexp.MustCompile(`\.config\.[cm]?[jt]s$`), "expui/fileTypes/config"},
	{regexp.MustCompile(`^\.(eslintrc|prettierrc|stylelintrc|babelrc|swcrc|lintstagedrc|commitlintrc|markdownlintrc)(\.|$)`), "expui/fileTypes/config"},
}
