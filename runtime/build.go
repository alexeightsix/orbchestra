package runtime

import (
	"archive/tar"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

// build is what a machine is made from: the flake, and the user's own module if there is one.
type build struct {
	id      string            // another one means other content
	machine string            // the configuration in what is sent
	wanted  string            // the configuration in the flake
	source  string            // the flake's folder
	module  map[string]string // see moduleFiles
}

// wrapper adds the module to a configuration of the flake, for people without a flake of
// their own. The configuration's name is in a file, so that it needs no quoting.
const wrapper = `{
  inputs.orbs.url = "path:/run/orbs-flake/flake";
  outputs = { orbs, ... }: {
    nixosConfigurations.orb = orbs.nixosConfigurations.${builtins.readFile ./machine}.extendModules {
      modules = [ ./module ];
    };
  };
}
`

func newBuild(config Config, driver string) (build, error) {
	if _, err := moduleFiles(config.Module); err != nil { // before the slow part
		return build{}, err
	}
	source, err := flakeSource(config.Flake)
	if err != nil {
		return build{}, err
	}
	return pack(source, config.For(driver).Machine, config.Module)
}

func pack(source, machine, module string) (build, error) {
	b := build{id: source + "#" + machine, machine: machine, wanted: machine, source: source}
	files, err := moduleFiles(module)
	if err != nil || files == nil {
		return b, err
	}
	sum, err := contentSum(files)
	if err != nil {
		return b, err
	}
	b.id, b.machine, b.module = b.id+"#"+sum, "orb", files
	return b, nil
}

// archive writes a tar of the flake, as a machine gets it. A flake may be many MB: it is made
// only when it is sent, and never held in memory.
func (b build) archive(w io.Writer) error {
	if b.module == nil {
		return archive(w, map[string]string{b.source: ""})
	}
	own, err := os.MkdirTemp("", "orbs-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(own)
	for name, text := range map[string]string{"flake.nix": wrapper, "machine": b.wanted} {
		if err := os.WriteFile(filepath.Join(own, name), []byte(text), 0o600); err != nil {
			return err
		}
	}
	files := maps.Clone(b.module)
	files[own], files[b.source] = "", "flake"
	return archive(w, files, ".git")
}

// reader gives what write writes. Close it, so that write ends too if not all is read.
func reader(write func(io.Writer) error) io.ReadCloser {
	in, out := io.Pipe()
	go func() { out.CloseWithError(write(out)) }()
	return in
}

// moduleFiles is where the module's file or folder goes, or nil without one.
func moduleFiles(module string) (map[string]string, error) {
	if module == "" {
		return nil, nil
	}
	path := expand(module)
	info, err := os.Stat(path)
	if err != nil {
		return nil, fail(400, "module: there is no %s.", module)
	}
	if info.IsDir() {
		if _, err := os.Stat(filepath.Join(path, "default.nix")); err != nil {
			return nil, fail(400, "module: the folder %s has no default.nix.", module)
		}
		return map[string]string{path: "module"}, nil
	}
	if !info.Mode().IsRegular() || !strings.HasSuffix(path, ".nix") {
		return nil, fail(400, "module: %s is not a .nix file, nor a folder with a default.nix.", module)
	}
	return map[string]string{path: "module/default.nix"}, nil
}

// contentSum is of what is in the files, whenever that was written. Without .git: it changes
// when the module doesn't.
func contentSum(files map[string]string) (string, error) {
	data := reader(func(w io.Writer) error { return archive(w, files, ".git") })
	defer data.Close()
	sum := sha256.New()
	for in := tar.NewReader(data); ; {
		header, err := in.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Sprintf("%x", sum.Sum(nil)), nil
		} else if err != nil {
			return "", err
		}
		fmt.Fprintf(sum, "%q %q %o %d\n", header.Name, header.Linkname, header.Mode, header.Size)
		if _, err := io.Copy(sum, in); err != nil {
			return "", err
		}
	}
}
