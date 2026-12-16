package vcs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Every git that naut starts is started here (TestGitRunsOnlyHere holds the
// rest of the tree to it), because git runs commands a repository's own
// configuration names: a file system monitor, hooks, content filters, text
// converters, a signing program, transports. A project directory can come
// from anywhere, .git included, and asking a controller for its program
// history must not run what it brought along.
//
// The user's own configuration (global, system, GIT_CONFIG_*) keeps working:
// identity, safe.directory, a globally installed filter, a signing program.
// Only what the repository itself sets is taken back, to the user's value or
// to git's default. Git has no switch for that, so Open reads the
// configuration with the scope of each value (which runs nothing) and
// overrides, per command line, each command a repository scope sets. That
// covers included files too: git gives their values the scope of the file
// that includes them.

// ErrRefused is a repository naut will not run git in, because it cannot
// keep the repository's own configuration from running commands there.
var ErrRefused = errors.New("naut does not run git here")

// neverFetch is set by NeverFetch.
var neverFetch atomic.Bool

// NeverFetch keeps every git this process starts from now on off the
// network, whoever's configuration asks for it. Reading the history of an
// ordinary partial clone otherwise fetches what is missing, from the address
// the repository names. A commit is refused, because its hooks can do
// anything, and so are add and reset, which only prepare one. Not covered is a
// clean filter of the user's own configuration: git can still run it when it
// reads a file for status or history. It is for sim-only, and nothing turns
// it back.
func NeverFetch() { neverFetch.Store(true) }

// errNeverFetch is what a commit, add and reset fail with after NeverFetch.
var errNeverFetch = fmt.Errorf("%w: nothing is committed in sim-only, where a hook could use the network", ErrRefused)

// Git runs git in one directory, with the repository's own commands off.
// It reflects the configuration at Open: open again after it may have changed.
type Git struct {
	dir string
	env []string
	// read and write are the -c overrides, for commands that only read and
	// for those that change the index or make a commit. noHooks goes with
	// every command but the commit itself.
	read, write, noHooks []string
	// noFetch is the setting with which the repository names a transport
	// command of its own; with one, a missing object of a partial clone is
	// not fetched.
	noFetch string
	// off is the content filters only the repository defines.
	off map[string]bool
}

// subcommands is what naut may run, and the options each needs on top of the
// configuration overrides. A subcommand not listed is refused: find out what
// a repository can make it run before adding one.
//
// describe has no --dirty here: it looks into submodules, each with a
// configuration of its own. Describe does it with Status.
var subcommands = map[string][]string{
	"rev-parse":    nil,
	"symbolic-ref": nil,
	"ls-tree":      nil,
	"ls-files":     nil,
	"cat-file":     nil,
	"check-attr":   nil,
	"describe":     nil,
	"log":          diffSafe,
	"show":         diffSafe,
	"status":       {"--ignore-submodules=dirty"},
	"add":          nil,
	"reset":        nil,
	"commit":       nil,
}

// diffSafe: a diff is the stored text, never a converter's or another diff
// program's output, and a submodule's change is its two commits.
var diffSafe = []string{"--no-ext-diff", "--no-textconv", "--no-show-signature", "--submodule=short"}

// configTimeout is for reading a few files. An included one that never ends
// must not hold the caller: the commit path waits with a lock held.
var configTimeout = 10 * time.Second

// Open reads the git configuration that applies in dir. env is git's
// environment, nil for this process's. A directory outside any repository
// opens too: the commands then fail as git does.
func Open(dir string, env []string) (*Git, error) {
	if env == nil {
		env = os.Environ()
	}
	g := &Git{dir: dir, env: env, off: map[string]bool{}}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), configTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "config", "--list", "--show-scope", "-z")
	cmd.Env = slices.Clone(env)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && strings.Contains(string(ee.Stderr), "show-scope") {
			return nil, fmt.Errorf("%w: git 2.26 or newer is needed", ErrRefused)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("reading the git configuration took more than %s", configTimeout)
		}
		return nil, gitError("config", err)
	}
	if err := g.overrides(string(out)); err != nil {
		return nil, err
	}
	return g, nil
}

// NothingThere reports whether an error of Open means there is no git or no
// such directory, not that the configuration there could not be read.
func NothingThere(err error) bool {
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist)
}

// overrides works out the -c options from `git config --list --show-scope -z`
// (<scope> NUL <key> LF <value> NUL).
func (g *Git) overrides(list string) error {
	repo := map[string]bool{}    // keys a repository scope sets
	outer := map[string]string{} // the last value from outside it
	bare := map[string]bool{}    // where that is a key without a value: true
	filters := map[string]bool{} // filter drivers a repository scope touches
	hooks := map[string]bool{}   // configured hooks a repository scope touches
	parts := strings.Split(list, "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		key, value, hasValue := strings.Cut(parts[i+1], "\n")
		if key == "gpg.openpgp.program" {
			key = "gpg.program" // two names of one setting: the last one wins
		}
		// Only these are the user's. A scope git may add is the repository's
		// until somebody has looked.
		if s := parts[i]; s == "system" || s == "global" || s == "command" {
			outer[key], bare[key] = value, !hasValue
			continue
		}
		repo[key] = true
		if name, ok := subsection(key, "filter"); ok {
			filters[name] = true
		}
		if name, ok := subsection(key, "hook"); ok {
			hooks[name] = true
		}
		if transportCommand(key) && g.noFetch == "" {
			g.noFetch = key
			if strings.HasPrefix(key, "credential.") {
				g.noFetch = "credential.helper" // an address can hold a password
			}
		}
	}
	// back is the -c option that gives a key the user's value again, or def.
	back := func(key, def string) string {
		if bare[key] {
			return key
		}
		if v, ok := outer[key]; ok {
			def = v
		}
		return key + "=" + def
	}

	both := []string{
		// A monitor only makes git faster; none is the same answer.
		"core.fsmonitor=false",
		// The automatic clean-up after a commit runs commands of its own
		// (gc.recentObjectsHook). The user's own git still does it.
		"gc.auto=0", "maintenance.auto=false",
	}
	for key, def := range map[string]string{
		"gpg.program":               "gpg",
		"gpg.x509.program":          "gpgsm",
		"gpg.ssh.program":           "ssh-keygen",
		"gpg.ssh.defaultkeycommand": "",
	} {
		if repo[key] {
			both = append(both, back(key, def))
		}
	}
	// hooksPath names no directory, so no hook is found there. Git 2.54 and
	// newer also take hooks from the configuration (hook.<name>.command),
	// wherever hooksPath points; each has a switch of its own. Older ones
	// ignore it.
	g.noHooks = []string{"core.hooksPath=/dev/null"}
	for name := range hooks {
		if strings.Contains(name, "=") {
			return cannotSwitchOff("hook", name)
		}
		g.noHooks = append(g.noHooks, "hook."+name+".enabled=false")
	}
	g.read = slices.Concat(both, g.noHooks)
	// Git as a local transport runs in the other repository, under that
	// one's configuration.
	g.read = append(g.read, "protocol.file.allow=never")
	g.write = both

	// Git LFS runs the repository's lfs.extension commands from its own
	// filter, so with one of those even the user's LFS filter is off.
	lfs := false
	for key := range repo {
		lfs = lfs || strings.HasPrefix(key, "lfs.extension.")
	}
	if lfs {
		filters["lfs"] = true
	}
	for name := range filters {
		if strings.Contains(name, "=") {
			return cannotSwitchOff("content filter", name)
		}
		p := "filter." + name + "."
		// The user's own filter of this name comes back where it can: git
		// takes even an empty process over a clean command, so one the
		// repository adds to the user's clean cannot be undone.
		mine := (outer[p+"clean"] != "" || outer[p+"process"] != "") &&
			!(repo[p+"process"] && outer[p+"process"] == "") && !(lfs && name == "lfs")
		if mine {
			for k, def := range map[string]string{"clean": "", "smudge": "", "process": "", "required": "false"} {
				if !repo[p+k] {
					continue
				}
				g.read = append(g.read, back(p+k, def))
				g.write = append(g.write, back(p+k, def))
			}
			continue
		}
		g.off[name] = true
		for _, k := range []string{"clean", "smudge", "process"} {
			g.read = append(g.read, p+k+"=")
			g.write = append(g.write, p+k+"=")
		}
		// Off, a filter's file only reads as changed. Storing it unfiltered
		// is another matter (an encrypting filter's plain text), so there
		// git must fail: "required" with no command does.
		g.read = append(g.read, p+"required=false")
		g.write = append(g.write, p+"required=true")
	}
	return nil
}

// subsection is the <name> of a key <section>.<name>.<variable>.
func subsection(key, section string) (string, bool) {
	rest, ok := strings.CutPrefix(key, section+".")
	dot := strings.LastIndexByte(rest, '.')
	if !ok || dot < 0 {
		return "", false
	}
	return rest[:dot], true
}

// cannotSwitchOff: -c takes everything up to the first "=" as the key, so
// what has one in its name cannot be overridden.
func cannotSwitchOff(what, name string) error {
	return fmt.Errorf("%w: the repository's git configuration defines a %s named %q, and a name with \"=\" cannot be switched off", ErrRefused, what, name)
}

// transportCommand reports whether a configuration key names a command that
// fetching runs, or allows a transport that is one. An uploadpack command
// runs on the host the remote's address names, with the user's ssh key, and
// the repository chooses both.
func transportCommand(key string) bool {
	switch key {
	case "core.sshcommand", "core.gitproxy", "core.askpass", "core.alternaterefscommand":
		return true
	}
	return strings.HasPrefix(key, "protocol.") ||
		strings.HasPrefix(key, "credential.") && strings.HasSuffix(key, "helper") ||
		strings.HasPrefix(key, "remote.") && (strings.HasSuffix(key, ".vcs") || strings.HasSuffix(key, ".uploadpack"))
}

// Command is git with args in the directory, ready to run; args[0] is the
// subcommand. No hook runs, but for `git commit`: the hooks there are how a
// repository's users check their commits, so those stay on.
func (g *Git) Command(ctx context.Context, args ...string) *exec.Cmd {
	extra, ok := subcommands[args[0]]
	if !ok {
		return &exec.Cmd{Err: fmt.Errorf("git %s is not on the list of commands naut runs (internal/vcs)", args[0])}
	}
	conf, env := g.read, slices.Clone(g.env)
	hooks := args[0] == "commit"
	if neverFetch.Load() && (hooks || args[0] == "add" || args[0] == "reset") {
		return &exec.Cmd{Err: errNeverFetch}
	}
	switch args[0] {
	case "commit":
		conf = g.write
	case "add", "reset":
		conf = slices.Concat(g.write, g.noHooks)
	}
	if neverFetch.Load() || g.noFetch != "" && !hooks { // a hook may push, with the repository's own transport
		env = append(env, "GIT_ALLOW_PROTOCOL=")
	}
	argv := []string{"-C", g.dir, "--no-pager"}
	for _, c := range conf {
		argv = append(argv, "-c", c)
	}
	argv = append(append(append(argv, args[0]), extra...), args[1:]...)
	cmd := exec.CommandContext(ctx, "git", argv...)
	cmd.Env = env
	return cmd
}

// Output runs git and returns its standard output.
func (g *Git) Output(args ...string) (string, error) {
	out, err := g.Command(context.Background(), args...).Output()
	if err != nil {
		err = gitError(args[0], err)
		if why := g.WhyNoFetch(err.Error()); why != "" {
			err = fmt.Errorf("%w (%s)", err, why)
		}
		return "", err
	}
	return string(out), nil
}

// WhyNoFetch explains a git message about a transport that is not allowed,
// where that is naut's doing: git says which transport, not why. It is ""
// for any other message.
func (g *Git) WhyNoFetch(message string) string {
	if !strings.Contains(message, "transport '") || !strings.Contains(message, "' not allowed") {
		return ""
	}
	if neverFetch.Load() {
		return "an object is missing from this partial clone, and naut does not fetch in sim-only"
	}
	if g.noFetch != "" {
		return fmt.Sprintf("an object is missing from this partial clone, and naut does not fetch it because the repository's own git configuration sets %q", g.noFetch)
	}
	if strings.Contains(message, "transport 'file'") {
		return "an object is missing from this partial clone, and naut does not fetch from a local path"
	}
	return ""
}

func gitError(sub string, err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		return fmt.Errorf("git %s: %s", sub, strings.TrimSpace(string(ee.Stderr)))
	}
	return fmt.Errorf("git %s: %w", sub, err)
}

// Status is `git status --porcelain` of pathspec, or of the whole repository
// for "". Git looks for changes inside a submodule by running git there,
// under the submodule's own configuration, so that part is done here with a
// Git of its own for each.
func (g *Git) Status(untracked bool, pathspec string) (string, error) {
	return g.status(untracked, pathspec, map[string]bool{})
}

func (g *Git) status(untracked bool, pathspec string, seen map[string]bool) (string, error) {
	if pathspec == "" {
		pathspec = ":/"
	}
	args := []string{"status", "--porcelain"}
	if !untracked {
		args = append(args, "--untracked-files=no")
	}
	out, err := g.Output(append(args, "--", pathspec)...)
	if err != nil {
		return "", err
	}
	files, err := g.Output("ls-files", "-s", "-z", "--", pathspec)
	if err != nil {
		return "", err
	}
	for _, e := range strings.Split(files, "\x00") {
		meta, path, ok := strings.Cut(e, "\t")
		if !ok || !strings.HasPrefix(meta, "160000 ") {
			continue
		}
		// seen ends the walk whatever the repositories say about each other.
		sub, err := filepath.EvalSymlinks(filepath.Join(g.dir, filepath.FromSlash(path)))
		if err != nil || seen[sub] {
			continue
		}
		seen[sub] = true
		if _, err := os.Lstat(filepath.Join(sub, ".git")); err != nil {
			continue // not checked out
		}
		s, err := Open(sub, slices.DeleteFunc(slices.Clone(g.env), repoVar))
		if err != nil {
			return "", fmt.Errorf("submodule %s: %w", path, err)
		}
		in, err := s.status(untracked, "", seen)
		if err != nil {
			return "", fmt.Errorf("submodule %s: %w", path, err)
		}
		if in != "" {
			out += " M " + path + "\n"
		}
	}
	return out, nil
}

// repoVar reports whether an environment entry says which repository git
// works in, which must not follow it into a submodule.
func repoVar(e string) bool {
	name, _, _ := strings.Cut(e, "=")
	switch name {
	case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_PREFIX":
		return true
	}
	return false
}

// Describe is `git describe --tags --always --dirty`.
func (g *Git) Describe() (string, error) {
	out, err := g.Output("describe", "--tags", "--always")
	if err != nil {
		return "", err
	}
	out = strings.TrimSpace(out)
	dirty, err := g.Status(false, "")
	if err != nil {
		return "", err
	}
	if dirty != "" {
		out += "-dirty"
	}
	return out, nil
}

// FilterOff names the first of paths whose content goes through a filter
// that is off because only the repository defines it. Committing that file
// would store it unfiltered.
func (g *Git) FilterOff(paths ...string) (path, filter string, err error) {
	if len(g.off) == 0 || len(paths) == 0 {
		return "", "", nil
	}
	out, err := g.Output(append([]string{"check-attr", "-z", "filter", "--"}, paths...)...)
	if err != nil {
		return "", "", err
	}
	f := strings.Split(out, "\x00") // path, "filter", value, ...
	for i := 0; i+2 < len(f); i += 3 {
		if g.off[f[i+2]] {
			return f[i], f[i+2], nil
		}
	}
	return "", "", nil
}

// Init makes dir a repository. It is a new one: there is no configuration of
// its own to read yet.
func Init(dir string) error {
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = dir
	return cmd.Run()
}
