// Package harnessmcp is the built-in harness MCP server: agents file change
// requests through it (spec §9.1).
package harnessmcp

import (
	"io"
	"io/fs"
	"path"
	"sort"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
)

type overlay struct {
	base  fs.FS
	files map[string]requests.ChangeSpec
	dirs  map[string]bool // parents of proposed (non-deleted) files
}

// Overlay shows the proposed files on top of base; a Delete hides the base file.
func Overlay(base fs.FS, changes []requests.ChangeSpec) fs.FS {
	o := &overlay{base: base, files: map[string]requests.ChangeSpec{}, dirs: map[string]bool{".": true}}
	for _, c := range changes {
		if !fs.ValidPath(c.Path) {
			continue
		}
		o.files[c.Path] = c
		if !c.Delete {
			for d := path.Dir(c.Path); d != "."; d = path.Dir(d) {
				o.dirs[d] = true
			}
		}
	}
	return o
}

func (o *overlay) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if c, ok := o.files[name]; ok {
		if c.Delete {
			return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
		}
		return &memFile{info: info{name: path.Base(name), size: int64(len(c.Content))}, data: c.Content}, nil
	}
	if fi, err := fs.Stat(o.base, name); err == nil && !fi.IsDir() {
		return o.base.Open(name)
	} else if err != nil && !o.dirs[name] {
		return nil, err
	}
	ents, err := o.ReadDir(name)
	if err != nil {
		return nil, err
	}
	return &dirFile{info: info{name: path.Base(name), dir: true}, ents: ents}, nil
}

func (o *overlay) ReadDir(name string) ([]fs.DirEntry, error) {
	byName := map[string]fs.DirEntry{}
	ents, err := fs.ReadDir(o.base, name)
	if err != nil && !o.dirs[name] {
		return nil, err
	}
	for _, e := range ents {
		byName[e.Name()] = e
	}
	for p, c := range o.files {
		if path.Dir(p) != name {
			continue
		}
		if c.Delete {
			delete(byName, path.Base(p))
		} else {
			byName[path.Base(p)] = fs.FileInfoToDirEntry(info{name: path.Base(p), size: int64(len(c.Content))})
		}
	}
	for d := range o.dirs {
		if d != "." && path.Dir(d) == name {
			if _, ok := byName[path.Base(d)]; !ok {
				byName[path.Base(d)] = fs.FileInfoToDirEntry(info{name: path.Base(d), dir: true})
			}
		}
	}
	out := make([]fs.DirEntry, 0, len(byName))
	for _, e := range byName {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out, nil
}

type info struct {
	name string
	size int64
	dir  bool
}

func (i info) Name() string { return i.name }
func (i info) Size() int64  { return i.size }
func (i info) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o555
	}
	return 0o444
}
func (i info) ModTime() time.Time { return time.Time{} }
func (i info) IsDir() bool        { return i.dir }
func (i info) Sys() any           { return nil }

type memFile struct {
	info info
	data string
	off  int
}

func (f *memFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *memFile) Close() error               { return nil }
func (f *memFile) Read(b []byte) (int, error) {
	if f.off >= len(f.data) {
		return 0, io.EOF
	}
	n := copy(b, f.data[f.off:])
	f.off += n
	return n, nil
}

type dirFile struct {
	info info
	ents []fs.DirEntry
	off  int
}

func (d *dirFile) Stat() (fs.FileInfo, error) { return d.info, nil }
func (d *dirFile) Close() error               { return nil }
func (d *dirFile) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.info.name, Err: fs.ErrInvalid}
}
func (d *dirFile) ReadDir(n int) ([]fs.DirEntry, error) {
	rest := d.ents[d.off:]
	if n <= 0 {
		d.off = len(d.ents)
		return rest, nil
	}
	if len(rest) == 0 {
		return nil, io.EOF
	}
	if n > len(rest) {
		n = len(rest)
	}
	d.off += n
	return rest[:n], nil
}
