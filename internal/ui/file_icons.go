package ui

import (
	"path/filepath"
	"strings"
)

// Glyphs are from Nerd Fonts' Devicons, Seti and Material Design collections:
// https://github.com/ryanoasis/nerd-fonts/blob/master/glyphnames.json
// Classification uses names only: never open a file just to choose its icon.
type fileIcon struct {
	glyph string
	color string
}

const folderIcon = "\U000f0256"

const (
	iconBlue   = "\x1b[38;5;75m"
	iconCyan   = "\x1b[38;5;81m"
	iconGreen  = "\x1b[38;5;114m"
	iconYellow = "\x1b[38;5;220m"
	iconOrange = "\x1b[38;5;208m"
	iconPurple = "\x1b[38;5;141m"
	iconPink   = "\x1b[38;5;205m"
	iconRed    = "\x1b[38;5;203m"
)

var fileIcons = map[string]fileIcon{
	"text":       {"\U000f09ee", muted},
	"go":         {"\ue724", iconCyan},
	"rust":       {"\ue7a8", iconOrange},
	"python":     {"\ue73c", iconYellow},
	"javascript": {"\ue781", iconYellow},
	"typescript": {"\ue8ca", iconBlue},
	"react":      {"\ue7ba", iconCyan},
	"ruby":       {"\ue739", iconRed},
	"java":       {"\ue738", iconOrange},
	"c":          {"\ue771", iconBlue},
	"cpp":        {"\ue7a3", iconBlue},
	"csharp":     {"\ue7b2", iconPurple},
	"swift":      {"\ue755", iconOrange},
	"kotlin":     {"\ue81b", iconPurple},
	"lua":        {"\ue826", iconBlue},
	"php":        {"\ue73d", iconPurple},
	"html":       {"\ue736", iconOrange},
	"css":        {"\ue749", iconBlue},
	"sass":       {"\ue74b", iconPink},
	"vue":        {"\ue8dc", iconGreen},
	"svelte":     {"\ue8b7", iconOrange},
	"docker":     {"\ue7b0", iconBlue},
	"git":        {"\ue702", iconOrange},
	"shell":      {"\ue795", iconGreen},
	"json":       {"\ue60b", iconYellow},
	"yaml":       {"\ue6a8", iconPurple},
	"config":     {"\ue615", muted},
	"make":       {"\ue673", iconOrange},
	"license":    {"\ue60a", iconYellow},
	"markdown":   {"\ue609", iconBlue},
	"zig":        {"\ue6a9", iconOrange},
	"nix":        {"\ue843", iconBlue},
	"npm":        {"\ue71e", iconRed},
	"image":      {"\U000f0eb0", iconPurple},
	"archive":    {"\U000f07b9", iconOrange},
	"database":   {"\U000f01bc", iconBlue},
	"pdf":        {"\U000f0226", iconRed},
	"env":        {"\U000f0bc5", iconYellow},
	"lock":       {"\U000f0341", iconYellow},
}

var extensionTypes = map[string]string{
	"go": "go", "rs": "rust", "py": "python", "pyi": "python", "pyw": "python",
	"js": "javascript", "mjs": "javascript", "cjs": "javascript", "ts": "typescript", "mts": "typescript", "cts": "typescript", "jsx": "react", "tsx": "react",
	"rb": "ruby", "java": "java", "c": "c", "h": "c", "cc": "cpp", "cpp": "cpp", "cxx": "cpp", "hpp": "cpp", "hh": "cpp", "cs": "csharp",
	"swift": "swift", "kt": "kotlin", "kts": "kotlin", "lua": "lua", "php": "php", "zig": "zig", "nix": "nix",
	"html": "html", "htm": "html", "css": "css", "scss": "sass", "sass": "sass", "vue": "vue", "svelte": "svelte",
	"json": "json", "jsonc": "json", "jsonl": "json", "yaml": "yaml", "yml": "yaml", "toml": "config", "ini": "config", "conf": "config", "cfg": "config", "xml": "config",
	"md": "markdown", "markdown": "markdown", "mdx": "markdown", "txt": "text", "rst": "text", "log": "text",
	"sh": "shell", "bash": "shell", "zsh": "shell", "fish": "shell", "ps1": "shell", "bat": "shell", "cmd": "shell",
	"png": "image", "jpg": "image", "jpeg": "image", "gif": "image", "svg": "image", "webp": "image", "ico": "image", "avif": "image",
	"zip": "archive", "gz": "archive", "bz2": "archive", "xz": "archive", "zst": "archive", "tar": "archive", "7z": "archive",
	"sql": "database", "db": "database", "sqlite": "database", "sqlite3": "database", "pdf": "pdf", "lock": "lock", "dockerfile": "docker",
}

func fileTypeIcon(path string) fileIcon {
	name := strings.ToLower(filepath.Base(path))
	kind := ""
	switch name {
	case "go.mod", "go.sum", "go.work", "go.work.sum":
		kind = "go"
	case "cargo.toml", "cargo.lock", "rust-toolchain", "rust-toolchain.toml":
		kind = "rust"
	case "package.json", "package-lock.json", ".npmrc":
		kind = "npm"
	case "makefile", "gnumakefile", "justfile":
		kind = "make"
	case ".gitignore", ".gitattributes", ".gitmodules", ".gitconfig":
		kind = "git"
	case "dockerfile", "containerfile", ".dockerignore", "compose.yml", "compose.yaml", "docker-compose.yml", "docker-compose.yaml":
		kind = "docker"
	case "readme", "changelog":
		kind = "markdown"
	case ".bashrc", ".bash_profile", ".zshrc", ".zshenv", ".profile":
		kind = "shell"
	case ".editorconfig", ".prettierrc", ".eslintrc":
		kind = "config"
	}
	if kind == "" {
		switch {
		case name == ".env" || strings.HasPrefix(name, ".env."):
			kind = "env"
		case name == "license" || name == "copying" || strings.HasPrefix(name, "license."):
			kind = "license"
		case strings.HasPrefix(name, "dockerfile.") || strings.HasPrefix(name, "containerfile."):
			kind = "docker"
		default:
			kind = extensionTypes[strings.TrimPrefix(filepath.Ext(name), ".")]
		}
	}
	if icon, ok := fileIcons[kind]; ok {
		return icon
	}
	return fileIcons["text"]
}
