package runtime

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// build is what a machine is made from: the flake, and the user's own module if there is one.
type build struct {
	id      string // another one means other content
	data    []byte // a tar of the flake to send
	machine string // the configuration in it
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
	b := build{id: source + "#" + machine, machine: machine}
	files, err := moduleFiles(module)
	if err != nil {
		return b, err
	}
	var data bytes.Buffer
	if files == nil {
		err := archive(&data, map[string]string{source: ""})
		b.data = data.Bytes()
		return b, err
	}
	// Without .git, here and below: it changes when the module doesn't.
	if err := archive(&data, files, ".git"); err != nil {
		return b, err
	}
	sum, err := contentSum(&data)
	if err != nil {
		return b, err
	}
	b.id, b.machine = b.id+"#"+sum, "orb"
	own, err := os.MkdirTemp("", "orbs-")
	if err != nil {
		return b, err
	}
	defer os.RemoveAll(own)
	for name, text := range map[string]string{"flake.nix": wrapper, "machine": machine} {
		if err := os.WriteFile(filepath.Join(own, name), []byte(text), 0o600); err != nil {
			return b, err
		}
	}
	files[own], files[source] = "", "flake"
	data.Reset()
	err = archive(&data, files, ".git")
	b.data = data.Bytes()
	return b, err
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

// contentSum is of what is in an archive, whenever that was written.
func contentSum(data io.Reader) (string, error) {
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
