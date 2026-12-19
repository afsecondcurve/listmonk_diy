package manager

import (
	"io"
	"log"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/knadh/listmonk/internal/urlsign"
	"github.com/knadh/listmonk/models"
)

// 每批只取一条合成记录，不启动 worker 或连接发送通道。
type windowStore struct{ Store }

func (windowStore) NextSubscribers(_, last, _ int) ([]models.Subscriber, error) {
	s := models.Subscriber{Email: "test@example.invalid"}
	s.ID = last + 1
	return []models.Subscriber{s}, nil
}

func newWindowPipe(t *testing.T, m *Manager) *pipe {
	t.Helper()
	c := &models.Campaign{ContentType: models.CampaignContentTypeHTML, Body: "test"}
	if err := c.CompileTemplate(m.TemplateFuncs(c)); err != nil {
		t.Fatal(err)
	}
	return &pipe{camp: c, m: m, wg: new(sync.WaitGroup), stopCh: make(chan struct{})}
}

func windowManager(rate int, duration time.Duration) *Manager {
	return New(Config{
		SlidingWindow: true, SlidingWindowDuration: duration, SlidingWindowRate: rate,
		UnsubURL: "https://example.invalid/%s/%s",
	}, windowStore{}, nil, urlsign.New(nil, false, 0, ""), log.New(io.Discard, "", 0))
}

func checkEnqueue(t *testing.T, p *pipe, id int, want time.Duration) {
	t.Helper()
	start := time.Now()
	if ok, err := p.NextSubscribers(); !ok || err != nil {
		t.Fatalf("NextSubscribers = %t, %v", ok, err)
	}
	if elapsed := time.Since(start); elapsed != want {
		t.Fatalf("queue wait = %s, want %s", elapsed, want)
	}
	msg := <-p.m.campMsgQ
	msg.pipe.wg.Done()
	if msg.pipe != p || msg.Subscriber.ID != id || len(p.m.campMsgQ) != 0 {
		t.Fatalf("unexpected queue contents for subscriber %d", id)
	}
}

func TestFixedWindowSharedAcrossCampaigns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := windowManager(2, time.Second)
		a, b := newWindowPipe(t, m), newWindowPipe(t, m)
		checkEnqueue(t, a, 1, 0)
		time.Sleep(250 * time.Millisecond)
		checkEnqueue(t, b, 1, 0)
		checkEnqueue(t, a, 2, 750*time.Millisecond)
		checkEnqueue(t, b, 2, 0)
		time.Sleep(time.Second)
		checkEnqueue(t, b, 3, 0)
	})
}

func TestFixedWindowAfterIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := windowManager(1, 2*time.Second)
		p := newWindowPipe(t, m)
		time.Sleep(3 * time.Second)
		checkEnqueue(t, p, 1, 0)
		checkEnqueue(t, p, 2, 2*time.Second)
		m.cfg.SlidingWindow = false
		checkEnqueue(t, p, 3, 0)
	})
}

func TestFixedWindowQueueBackpressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := windowManager(1, time.Second)
		p := newWindowPipe(t, m)
		m.campMsgQ = make(chan CampaignMessage, 1)
		m.campMsgQ <- CampaignMessage{}
		done := make(chan bool, 1)
		go func() {
			more, err := p.NextSubscribers()
			done <- more && err == nil
		}()
		synctest.Wait()
		time.Sleep(3 * time.Second)
		<-m.campMsgQ
		if !<-done {
			t.Fatal("failed to enqueue after queue drained")
		}
		msg := <-m.campMsgQ
		msg.pipe.wg.Done()
		checkEnqueue(t, p, 2, time.Second)
	})
}

func TestFixedWindowStop(t *testing.T) {
	for _, block := range []string{"window", "queue"} {
		t.Run(block, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := windowManager(1, time.Hour)
				p := newWindowPipe(t, m)
				if block == "window" {
					checkEnqueue(t, p, 1, 0)
				} else {
					m.campMsgQ = make(chan CampaignMessage)
				}
				start := time.Now()
				done := make(chan bool, 1)
				go func() {
					more, err := p.NextSubscribers()
					done <- !more && err == nil
				}()
				synctest.Wait()
				p.Stop(false)
				p.Stop(false)
				if !<-done || len(m.campMsgQ) != 0 || time.Since(start) != 0 {
					t.Fatal("stopped campaign waited or enqueued a message")
				}
				p.wg.Wait()
				if block == "window" {
					// 暂停任务不清空其他任务共用的窗口，也不多消耗一次额度。
					checkEnqueue(t, newWindowPipe(t, m), 1, time.Hour)
				}
			})
		})
	}
}
