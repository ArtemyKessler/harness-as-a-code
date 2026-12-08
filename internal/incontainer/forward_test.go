package incontainer

import (
	"bufio"
	"context"
	"io"
	"net"
	"strconv"
	"testing"
)

func TestParseForwards(t *testing.T) {
	rs, err := ParseForwards("5434=db:5432,6380=cache:6379")
	if err != nil || len(rs) != 2 || rs[0] != (ForwardRule{Local: 5434, Target: "db:5432"}) || rs[1].Target != "cache:6379" {
		t.Fatal(rs, err)
	}
	for _, bad := range []string{"x=db:1", "5434=db", "5434"} {
		if _, err := ParseForwards(bad); err == nil {
			t.Error(bad)
		}
	}
	if rs, err := ParseForwards(""); err != nil || len(rs) != 0 {
		t.Fatal("empty", rs, err)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestStartForwardsCopies(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	local := freePort(t)
	if err := StartForwards(ctx, []ForwardRule{{Local: local, Target: echo.Addr().String()}}, io.Discard); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(local))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("ping\n"))
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || line != "ping\n" {
		t.Fatalf("%q %v", line, err)
	}
}
