package lock

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestHashFileKnown(t *testing.T) {
	got, err := HashFile(fstest.MapFS{"a": {Data: []byte("abc")}}, "a")
	if err != nil || got != "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("%s %v", got, err)
	}
}

func TestHashTreeOrderIndependent(t *testing.T) {
	a := fstest.MapFS{"d/x": {Data: []byte("1")}, "d/sub/y": {Data: []byte("2")}}
	b := fstest.MapFS{}
	b["d/sub/y"] = &fstest.MapFile{Data: []byte("2")}
	b["d/x"] = &fstest.MapFile{Data: []byte("1")}
	ha, _ := HashTree(a, "d")
	hb, _ := HashTree(b, "d")
	if ha != hb || ha == "" {
		t.Fatalf("%s != %s", ha, hb)
	}
}

func TestHashTreeDetectsRename(t *testing.T) {
	a, _ := HashTree(fstest.MapFS{"d/x": {Data: []byte("1")}}, "d")
	b, _ := HashTree(fstest.MapFS{"d/z": {Data: []byte("1")}}, "d")
	if a == b {
		t.Fatal("rename not detected")
	}
}

func TestHashTreeIgnoresEmptyDirs(t *testing.T) {
	a, _ := HashTree(fstest.MapFS{"d/x": {Data: []byte("1")}}, "d")
	b, _ := HashTree(fstest.MapFS{"d/x": {Data: []byte("1")}, "d/empty": {Mode: 0o755 | 1<<31}}, "d")
	if a != b {
		t.Fatal("empty dir changed hash")
	}
}

func TestHashTreeSymlinkNotFollowed(t *testing.T) {
	a := fstest.MapFS{"d/x": {Data: []byte("1")}, "d/link": {Data: []byte("/etc/hostname"), Mode: fs.ModeSymlink}}
	b := fstest.MapFS{"d/x": {Data: []byte("1")}, "d/link": {Data: []byte("/etc/hostname"), Mode: fs.ModeSymlink}}
	ha, err := HashTree(a, "d")
	if err != nil {
		t.Fatal(err)
	}
	hb, _ := HashTree(b, "d")
	c, _ := HashTree(fstest.MapFS{"d/x": {Data: []byte("1")}}, "d")
	if ha != hb || ha == c {
		t.Fatal("symlink not represented in hash")
	}
}
