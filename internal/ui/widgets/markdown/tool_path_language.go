package markdown

import "strings"

// This table is the installed util/code-language languageForPath map. Diff
// banners compare canonical ids (JavaScript and TypeScript remain distinct).
var toolExtensionLanguages = func() map[string]string {
	groups := map[string]string{
		"typescript": "ts tsx mts cts", "javascript": "js jsx mjs cjs", "shellscript": "sh bash zsh", "fish": "fish", "json": "json jsonc jsonl ndjson ipynb", "csv": "csv",
		"python": "py pyw pyi", "ruby": "rb rake gemspec", "go": "go", "rust": "rs", "java": "java", "c": "c h", "cpp": "cc cpp cxx hh hpp hxx", "csharp": "cs",
		"kotlin": "kt kts", "swift": "swift", "php": "php", "yaml": "yaml yml", "toml": "toml", "ini": "ini conf cfg properties", "dotenv": "env", "log": "log", "diff": "diff patch", "http": "http",
		"markdown": "md markdown", "mdx": "mdx", "rst": "rst", "latex": "tex sty cls", "bibtex": "bib", "asciidoc": "adoc", "html": "html htm xhtml", "css": "css", "scss": "scss", "less": "less", "sql": "sql",
		"xml": "xml xsd xsl xslt plist svg", "lua": "lua", "bat": "bat cmd", "powershell": "ps1 psm1 psd1", "r": "r", "julia": "jl", "dart": "dart", "scala": "scala", "clojure": "clj cljs edn", "erlang": "erl hrl",
		"elixir": "ex exs", "haskell": "hs", "fsharp": "fs fsi fsx", "vb": "vb", "perl": "pl pm", "verilog": "v", "system-verilog": "sv svh", "graphql": "graphql gql", "proto": "proto", "hcl": "tf tfvars hcl",
		"nix": "nix", "vue": "vue", "svelte": "svelte", "make": "makefile mk", "cmake": "cmake", "groovy": "gradle groovy",
	}
	result := map[string]string{}
	for language, extensions := range groups {
		for _, extension := range strings.Fields(extensions) {
			result[extension] = language
		}
	}
	return result
}()

func toolLanguageForPath(path string) string {
	path = path[strings.LastIndexAny(path, `/\`)+1:]
	dot := strings.LastIndex(path, ".")
	if dot < 0 {
		return ""
	}
	return toolExtensionLanguages[strings.ToLower(path[dot+1:])]
}

// ToolDiffLanguage resolves the shared banner language only when all paths have
// the same installed canonical id. Missing/unknown hints return plain fallback.
func ToolDiffLanguage(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	first := toolLanguageForPath(paths[0])
	for _, path := range paths[1:] {
		if toolLanguageForPath(path) != first {
			return ""
		}
	}
	return first
}

var codeBlockFilenameByLanguage = map[string]string{
	"sh":             "script.sh",
	"bash":           "script.sh",
	"zsh":            "script.sh",
	"shell":          "script.sh",
	"shellscript":    "script.sh",
	"fish":           "script.fish",
	"ps":             "script.ps1",
	"ps1":            "script.ps1",
	"powershell":     "script.ps1",
	"bat":            "script.bat",
	"batch":          "script.bat",
	"cmd":            "script.bat",
	"go":             "snippet.go",
	"golang":         "snippet.go",
	"py":             "snippet.py",
	"python":         "snippet.py",
	"js":             "snippet.js",
	"javascript":     "snippet.js",
	"mjs":            "snippet.mjs",
	"cjs":            "snippet.cjs",
	"jsx":            "snippet.jsx",
	"ts":             "snippet.ts",
	"typescript":     "snippet.ts",
	"tsx":            "snippet.tsx",
	"rs":             "snippet.rs",
	"rust":           "snippet.rs",
	"rb":             "snippet.rb",
	"ruby":           "snippet.rb",
	"java":           "snippet.java",
	"c":              "snippet.c",
	"cpp":            "snippet.cpp",
	"c++":            "snippet.cpp",
	"cc":             "snippet.cc",
	"cxx":            "snippet.cxx",
	"cs":             "snippet.cs",
	"csharp":         "snippet.cs",
	"kt":             "snippet.kt",
	"kotlin":         "snippet.kt",
	"swift":          "snippet.swift",
	"php":            "snippet.php",
	"json":           "snippet.json",
	"jsonc":          "snippet.jsonc",
	"yaml":           "snippet.yaml",
	"yml":            "snippet.yml",
	"toml":           "snippet.toml",
	"ini":            "snippet.ini",
	"properties":     "snippet.properties",
	"env":            "snippet.env",
	"dotenv":         "snippet.env",
	"md":             "snippet.md",
	"markdown":       "snippet.md",
	"mdx":            "snippet.mdx",
	"html":           "snippet.html",
	"htm":            "snippet.html",
	"css":            "snippet.css",
	"scss":           "snippet.scss",
	"less":           "snippet.less",
	"sql":            "snippet.sql",
	"xml":            "snippet.xml",
	"svg":            "snippet.svg",
	"lua":            "snippet.lua",
	"csv":            "snippet.csv",
	"log":            "snippet.log",
	"diff":           "snippet.diff",
	"patch":          "snippet.patch",
	"http":           "snippet.http",
	"rst":            "snippet.rst",
	"tex":            "snippet.tex",
	"latex":          "snippet.tex",
	"bib":            "snippet.bib",
	"bibtex":         "snippet.bib",
	"adoc":           "snippet.adoc",
	"asciidoc":       "snippet.adoc",
	"r":              "snippet.r",
	"jl":             "snippet.jl",
	"julia":          "snippet.jl",
	"dart":           "snippet.dart",
	"scala":          "snippet.scala",
	"clj":            "snippet.clj",
	"clojure":        "snippet.clj",
	"erl":            "snippet.erl",
	"erlang":         "snippet.erl",
	"ex":             "snippet.ex",
	"exs":            "snippet.exs",
	"elixir":         "snippet.ex",
	"hs":             "snippet.hs",
	"haskell":        "snippet.hs",
	"fs":             "snippet.fs",
	"fsharp":         "snippet.fs",
	"vb":             "snippet.vb",
	"vbnet":          "snippet.vb",
	"pl":             "snippet.pl",
	"perl":           "snippet.pl",
	"v":              "snippet.v",
	"verilog":        "snippet.v",
	"sv":             "snippet.sv",
	"systemverilog":  "snippet.sv",
	"system-verilog": "snippet.sv",
	"gql":            "snippet.graphql",
	"graphql":        "snippet.graphql",
	"proto":          "snippet.proto",
	"protobuf":       "snippet.proto",
	"tf":             "snippet.tf",
	"tfvars":         "snippet.tfvars",
	"hcl":            "snippet.hcl",
	"nix":            "snippet.nix",
	"vue":            "snippet.vue",
	"svelte":         "snippet.svelte",
	"make":           "Makefile",
	"makefile":       "Makefile",
	"mk":             "snippet.mk",
	"cmake":          "CMakeLists.txt",
	"dockerfile":     "Dockerfile",
	"docker":         "Dockerfile",
	"groovy":         "snippet.groovy",
	"gradle":         "build.gradle",
}

// DefaultCodeBlockFilename returns a safe default filename inferred from a
// fenced code block's language hint, falling back to "snippet.txt".
func DefaultCodeBlockFilename(language string) string {
	lang := strings.ToLower(strings.TrimSpace(language))
	if name, ok := codeBlockFilenameByLanguage[lang]; ok {
		return name
	}
	if grammar := toolGrammarForHint(lang); grammar != "" {
		if name, ok := codeBlockFilenameByLanguage[grammar]; ok {
			return name
		}
	}
	return "snippet.txt"
}
