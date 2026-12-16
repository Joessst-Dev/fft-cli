package component

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// unpack writes an archive's contents into dir.
//
// Both formats GoReleaser produces are supported on every platform, chosen by the
// asset's name rather than by GOOS: a user who downloaded the wrong archive should
// be told that it is the wrong archive, not that the file is corrupt.
func unpack(name string, archive []byte, dir string) error {
	var extract func([]byte, *os.Root) error
	switch {
	case strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz"):
		extract = unpackTarGz
	case strings.HasSuffix(name, ".zip"):
		extract = unpackZip
	default:
		return fmt.Errorf("%s is neither a .tar.gz nor a .zip", name)
	}

	root, err := openRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return extract(archive, root)
}

// openRoot opens the directory an archive is unpacked into as an os.Root, so that
// containment is the kernel's to enforce rather than a property of the path strings
// alone: a write that would resolve outside dir — through "..", or through a symlink
// that is already there — fails, whatever localPath made of its name.
func openRoot(dir string) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", dir, err)
	}
	return root, nil
}

func unpackTarGz(archive []byte, root *os.Root) error {
	gzipReader, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return fmt.Errorf("read the archive: %w", err)
	}
	defer func() { _ = gzipReader.Close() }()

	tarReader := tar.NewReader(gzipReader)
	budget := &writeBudget{}
	for files := 0; ; files++ {
		if files > maxFiles {
			return fmt.Errorf("the archive holds more than %d files", maxFiles)
		}

		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the archive: %w", err)
		}

		switch header.Typeflag {
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
			// Not a file: a pax extended-header record, which git and some tar tools
			// prepend. It carries no path of its own to unpack — skip it, rather than
			// reject the whole archive as "not a regular file".
			continue
		}

		if err := unpackTarEntry(root, header, tarReader, budget); err != nil {
			return err
		}
	}
}

// unpackTarEntry writes one tar entry into root, which must be a directory or a
// regular file.
func unpackTarEntry(root *os.Root, header *tar.Header, contents io.Reader, budget *writeBudget) error {
	name, err := localPath(header.Name)
	if err != nil {
		return err
	}

	switch header.Typeflag {
	case tar.TypeDir:
		return mkdirAll(root, name)
	case tar.TypeReg:
		return writeFile(root, name, contents, modeFor(header.FileInfo().Mode()), budget)
	default:
		// Symlinks especially: a link is a second way to name a file, and every
		// argument localPath makes about paths would have to be made again about where
		// the link points. A component has no need of one.
		return fmt.Errorf("the archive contains %q, which is not a regular file or a directory", header.Name)
	}
}

func unpackZip(archive []byte, root *os.Root) error {
	zipReader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return fmt.Errorf("read the archive: %w", err)
	}
	if len(zipReader.File) > maxFiles {
		return fmt.Errorf("the archive holds more than %d files", maxFiles)
	}

	budget := &writeBudget{}
	for _, entry := range zipReader.File {
		if err := unpackZipEntry(root, entry, budget); err != nil {
			return err
		}
	}
	return nil
}

// unpackZipEntry writes one zip entry into root, which must be a directory or a
// regular file.
func unpackZipEntry(root *os.Root, entry *zip.File, budget *writeBudget) error {
	name, err := localPath(entry.Name)
	if err != nil {
		return err
	}

	if entry.FileInfo().IsDir() {
		return mkdirAll(root, name)
	}
	if !entry.FileInfo().Mode().IsRegular() {
		return fmt.Errorf("the archive contains %q, which is not a regular file or a directory", entry.Name)
	}

	contents, err := entry.Open()
	if err != nil {
		return fmt.Errorf("read %s from the archive: %w", entry.Name, err)
	}
	err = writeFile(root, name, contents, modeFor(entry.FileInfo().Mode()), budget)
	_ = contents.Close()
	return err
}

// modeFor normalises an archive entry's mode to one of two: executable or not.
//
// What a tarball records is whoever built it's umask, and reproducing it faithfully
// is how a component arrives group-writable. The one bit that carries meaning is
// whether the file is meant to be run.
func modeFor(mode fs.FileMode) fs.FileMode {
	if mode&0o111 != 0 {
		return execMode
	}
	return fileMode
}

// writeBudget caps the total bytes an archive may unpack to.
//
// The per-file cap alone bounds one file; this bounds the sum, so a small archive of
// many near-cap files cannot fill the disk. It is defence in depth behind the
// checksum — an archive that reaches this point already matched the digest the
// release published — but a running total costs nothing and closes the gap for a
// hostile *release*, which the checksum cannot.
type writeBudget struct{ written int64 }

// maxTotal is the ceiling on an unpacked component: generous for a static binary and
// its manifest, and far below a disk-filling bomb.
const maxTotal = 512 << 20

func (b *writeBudget) add(size int64) error {
	b.written += size
	if b.written > maxTotal {
		return fmt.Errorf("the archive unpacks to more than %d bytes", maxTotal)
	}
	return nil
}

// mkdirAll creates a directory, and its parents, inside root.
func mkdirAll(root *os.Root, name string) error {
	if err := root.MkdirAll(name, dirMode); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Join(root.Name(), name), err)
	}
	return nil
}

// writeFile creates one file of an unpacked archive, capped per file and against the
// archive's running total, so that a small archive cannot decompress into a large
// disk.
func writeFile(root *os.Root, name string, contents io.Reader, mode fs.FileMode, budget *writeBudget) error {
	if err := mkdirAll(root, filepath.Dir(name)); err != nil {
		return err
	}

	target := filepath.Join(root.Name(), name)
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("create %s: %w", target, err)
	}
	defer func() { _ = file.Close() }()

	written, err := io.Copy(file, io.LimitReader(contents, maxFile+1))
	if err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	if written > maxFile {
		return fmt.Errorf("write %s: larger than %d bytes", target, maxFile)
	}
	if err := budget.add(written); err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	return file.Close()
}

// copyTree copies a local component directory into the staging directory, which is
// how `fft component install --path` works.
//
// It is a copy rather than a symlink on purpose: a component that lives wherever it
// was built is a component that changes, or vanishes, without fft knowing. An
// installed one is a snapshot.
func copyTree(sourceDir, stagingDir string) error {
	info, err := os.Stat(sourceDir)
	if err != nil {
		return fmt.Errorf("read %s: %w", sourceDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory: --path takes an unpacked component", sourceDir)
	}

	root, err := openRoot(stagingDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	files := 0
	budget := &writeBudget{}
	return filepath.WalkDir(sourceDir, func(path string, dirEntry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return copyEntry(root, sourceDir, path, dirEntry, &files, budget)
	})
}

// copyEntry copies one entry of the tree copyTree walks into root, counting each
// file against maxFiles.
func copyEntry(root *os.Root, sourceDir, path string, dirEntry fs.DirEntry, files *int, budget *writeBudget) error {
	relative, err := filepath.Rel(sourceDir, path)
	if err != nil {
		return err
	}
	if relative == "." {
		return nil
	}

	name, err := localPath(filepath.ToSlash(relative))
	if err != nil {
		return err
	}

	if dirEntry.IsDir() {
		return mkdirAll(root, name)
	}
	if *files++; *files > maxFiles {
		return fmt.Errorf("%s holds more than %d files", sourceDir, maxFiles)
	}

	fileInfo, err := dirEntry.Info()
	if err != nil {
		return err
	}
	if !fileInfo.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}

	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()

	return writeFile(root, name, file, modeFor(fileInfo.Mode()), budget)
}

// marshalManifest renders a manifest back to YAML, which is what Commit writes so
// that the installed copy records where it came from.
func marshalManifest(manifest Manifest) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)

	if err := encoder.Encode(manifest); err != nil {
		return nil, fmt.Errorf("render %s: %w", ManifestName, err)
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("render %s: %w", ManifestName, err)
	}
	return buffer.Bytes(), nil
}
