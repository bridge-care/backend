package notification

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestSendEmailReceivesSMTPFailureThenSuccess(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	received := make(chan string, 1)
	served := make(chan error, 1)
	go func() {
		for retry := 0; retry < 2; retry++ {
			conn, err := listener.Accept()
			if err != nil {
				served <- err
				return
			}
			err = serveSMTP(conn, retry == 0, received)
			_ = conn.Close()
			if err != nil {
				served <- err
				return
			}
		}
		served <- nil
	}()
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatal("expected TCP listener")
	}
	cfg := Config{SMTPHost: "127.0.0.1", SMTPPort: addr.Port, SMTPFromEmail: "test@example.test"}
	svc := NewNotificationService(t.Context(), cfg, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := svc.SendEmail(ctx, "patient@example.test", "Kabar pesanan", "<p>Pesanan HC-01</p>"); err == nil {
		t.Fatal("SMTP rejection swallowed")
	}
	if err := svc.SendEmail(ctx, "patient@example.test", "Kabar pesanan", "<p>Pesanan HC-01</p>"); err != nil {
		t.Fatal(err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-received:
		if !strings.Contains(msg, "Subject: Kabar pesanan") || !strings.Contains(msg, "<p>Pesanan HC-01</p>") {
			t.Fatalf("unexpected message: %s", msg)
		}
	default:
		t.Fatal("message not received")
	}
}

func serveSMTP(conn net.Conn, fail bool, received chan<- string) error {
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if _, err := fmt.Fprint(conn, "220 local.test ESMTP\r\n"); err != nil {
		return err
	}
	r := bufio.NewReader(conn)
	var payload strings.Builder
	reading := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		reply := "250 OK\r\n"
		switch {
		case reading && line == ".\r\n":
			reading = false
			received <- payload.String()
		case reading:
			payload.WriteString(line)
			continue
		case strings.HasPrefix(line, "RCPT ") && fail:
			_, err := fmt.Fprint(conn, "450 try again\r\n")
			return err
		case strings.HasPrefix(line, "DATA"):
			reading = true
			reply = "354 enter data\r\n"
		case strings.HasPrefix(line, "QUIT"):
			_, err := fmt.Fprint(conn, "221 bye\r\n")
			return err
		}
		if _, err := fmt.Fprint(conn, reply); err != nil {
			return err
		}
	}
}
