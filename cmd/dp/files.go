package main

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
)

// mostBytes is how much one copy may send back.
const mostBytes = 256 << 20

// pack writes the files that match the patterns as a tar, as seen from the
// folder it runs in. It follows no link out of that folder.
func pack(patterns []string, stdout, stderr io.Writer) error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	in := root.FS()
	out := tar.NewWriter(stdout)
	left := int64(mostBytes)
	seen := map[string]bool{}
	add := func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if seen[name] || entry.IsDir() {
			return nil
		}
		seen[name] = true
		if !entry.Type().IsRegular() {
			fmt.Fprintf(stderr, "dp: %s is not a plain file and is left out\n", name)
			return nil
		}
		file, err := in.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		if left -= info.Size(); left < 0 {
			return fmt.Errorf("the files are larger than %d MiB together", mostBytes>>20)
		}
		if err := out.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: info.Size(), Mode: int64(info.Mode().Perm()), ModTime: info.ModTime()}); err != nil {
			return err
		}
		if _, err := io.CopyN(out, file, info.Size()); err != nil {
			return fmt.Errorf("%s: %w", name, err) // it became shorter meanwhile
		}
		return nil
	}
	for _, pattern := range patterns {
		names, err := fs.Glob(in, path.Clean(pattern))
		if err != nil {
			return err
		}
		if len(names) == 0 {
			fmt.Fprintf(stderr, "dp: no file matches %s\n", pattern)
		}
		for _, name := range names {
			if err := fs.WalkDir(in, name, add); err != nil {
				return err
			}
		}
	}
	return out.Close()
}

// unpack writes a tar's files below a folder, and nothing outside it: a copy
// ran the job's tests, so what it sends is not trusted.
func unpack(from io.Reader, folder string) (files int, err error) {
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return 0, err
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	in := tar.NewReader(from)
	left := int64(mostBytes)
	for {
		header, err := in.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return files, err
		}
		if header.Typeflag != tar.TypeReg {
			return files, fmt.Errorf("%s is not a plain file", header.Name)
		}
		if left -= header.Size; left < 0 {
			return files, errors.New("they are too large")
		}
		if err := root.MkdirAll(path.Dir(header.Name), 0o755); err != nil {
			return files, err
		}
		file, err := root.OpenFile(header.Name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fs.FileMode(header.Mode)&0o755|0o600)
		if err != nil {
			return files, err
		}
		_, err = io.Copy(file, in)
		if err := errors.Join(err, file.Close()); err != nil {
			return files, err
		}
		files++
	}
}

// receiver puts what each copy sends back into a folder of its own.
type receiver struct {
	into   string
	copies map[int]*arrival
}

type arrival struct {
	to    *io.PipeWriter
	files int
	err   error
	done  chan struct{}
}

func (r *receiver) folder(copy int) string { return filepath.Join(r.into, strconv.Itoa(copy)) }

func (r *receiver) write(copy int, data []byte) {
	a := r.copies[copy]
	if a == nil {
		from, to := io.Pipe()
		a = &arrival{to: to, done: make(chan struct{})}
		r.copies[copy] = a
		go func() {
			defer close(a.done)
			a.files, a.err = unpack(from, r.folder(copy))
			_, _ = io.Copy(io.Discard, from) // so that write never waits for a reader that gave up
		}()
	}
	_, _ = a.to.Write(data)
}

// end waits for a copy's files. It fails unless all of them have arrived.
func (r *receiver) end(copy int) (int, error) {
	a := r.copies[copy]
	if a == nil {
		return 0, errors.New("nothing was sent")
	}
	delete(r.copies, copy)
	// A plain end would let a tar that was cut off between two files pass for a whole one.
	_ = a.to.CloseWithError(io.ErrUnexpectedEOF)
	<-a.done
	return a.files, a.err
}
