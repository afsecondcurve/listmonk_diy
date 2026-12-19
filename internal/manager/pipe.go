package manager

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/knadh/listmonk/models"
	"github.com/paulbellamy/ratecounter"
)

type pipe struct {
	camp *models.Campaign
	rate *ratecounter.RateCounter
	wg   *sync.WaitGroup

	// This is a running total of all sends used for reporting in the stats API.
	totalSent  atomic.Int64
	errors     atomic.Uint64
	stopped    atomic.Bool
	stopCh     chan struct{}
	withErrors atomic.Bool

	lastFetched int

	m *Manager
}

// newPipe adds a campaign to the process queue.
func (m *Manager) newPipe(c *models.Campaign) (*pipe, error) {
	// Validate messenger.
	if _, ok := m.messengers[c.Messenger]; !ok {
		m.store.UpdateCampaignStatus(c.ID, models.CampaignStatusCancelled)
		return nil, fmt.Errorf("unknown messenger %s on campaign %s", c.Messenger, c.Name)
	}

	// Resolve any inline images before compiling the template.
	if err := m.LoadInlineImages(c); err != nil {
		return nil, err
	}

	// Load the template.
	if err := c.CompileTemplate(m.TemplateFuncs(c)); err != nil {
		return nil, err
	}

	// Load any media/attachments.
	if err := m.attachMedia(c); err != nil {
		return nil, err
	}

	// Add the campaign to the active map.
	p := &pipe{
		camp: c,

		rate:   ratecounter.NewRateCounter(time.Minute),
		wg:     &sync.WaitGroup{},
		stopCh: make(chan struct{}),
		m:      m,
	}

	p.totalSent.Store(int64(c.Sent))

	// Increment the waitgroup so that Wait() blocks immediately. This is necessary
	// as a campaign pipe is created first and subscribers/messages under it are
	// fetched asynchronolusly later. The messages each add to the wg and that
	// count is used to determine the exhaustion/completion of all messages.
	p.wg.Add(1)

	go func() {
		// Wait for all the messages in the campaign to be processed
		// (successfully or skipped after errors or cancellation).
		p.wg.Wait()

		p.cleanup()
	}()

	m.pipesMut.Lock()
	m.pipes[c.ID] = p
	m.pipesMut.Unlock()
	return p, nil
}

// NextSubscribers processes the next batch of subscribers in a given campaign.
// It returns a bool indicating whether any subscribers were processed
// in the current batch or not. A false indicates that all subscribers
// have been processed, or that a campaign has been paused or cancelled.
func (p *pipe) NextSubscribers() (bool, error) {
	if p.stopped.Load() {
		return false, nil
	}

	// Fetch the next batch of subscribers from a 'running' campaign.
	subs, err := p.m.store.NextSubscribers(p.camp.ID, p.lastFetched, p.m.cfg.BatchSize)
	if err != nil {
		return false, fmt.Errorf("error fetching campaign subscribers (%s): %v", p.camp.Name, err)
	}

	// There are no subscribers from the query. Either all subscribers on the campaign
	// have been processed, or the campaign has changed from 'running' to 'paused' or 'cancelled'.
	if len(subs) == 0 {
		return false, nil
	}

	// 只推进本次扫描的内存游标；未领取的记录在下次恢复时仍为 pending。
	p.lastFetched = subs[len(subs)-1].ID

	m := p.m
	limited := m.cfg.SlidingWindow && m.cfg.SlidingWindowRate > 0 && m.cfg.SlidingWindowDuration >= time.Second

	// Push messages.
	for _, s := range subs {
		// 仅下一封需要额度时才等待，最后一封入队后可直接结束任务。
		// 在渲染前等待，避免提前生成带有效期的个人链接。
		if limited && m.slidingCount >= m.cfg.SlidingWindowRate {
			if wait := m.cfg.SlidingWindowDuration - time.Since(m.slidingStart); wait > 0 {
				m.log.Printf("campaign queue limit reached (%d per %s), waiting %s", m.slidingCount, m.cfg.SlidingWindowDuration, wait)
				select {
				case <-p.stopCh:
					return false, nil
				case <-time.After(wait):
				}
			}
		}
		if p.stopped.Load() {
			return false, nil
		}

		msg, err := p.newMessage(s)
		if err != nil {
			p.m.log.Printf("error rendering campaign %d subscriber %d", p.camp.ID, s.ID)
			if _, err := p.m.store.ClaimDelivery(p.camp.ID, s, "", "render_failed"); err != nil {
				p.stopOnStoreError(err)
				return false, nil
			}
			p.OnError()
			continue
		}

		select {
		case <-p.stopCh:
			// newMessage 已登记等待计数，未入队时没有 worker 负责释放。
			p.wg.Done()
			return false, nil
		case m.campMsgQ <- msg:
		}

		// 队列阻塞可能跨过窗口边界，按实际入队时刻重置并计入新窗口。
		if limited {
			now := time.Now()
			if now.Sub(m.slidingStart) >= m.cfg.SlidingWindowDuration {
				m.slidingStart = now
				m.slidingCount = 0
			}
			m.slidingCount++
		}
	}

	return true, nil
}

// OnError keeps track of the number of errors that occur while sending messages
// and pauses the campaign if the error threshold is met.
func (p *pipe) OnError() {
	if p.m.cfg.MaxSendErrors < 1 {
		return
	}

	// If the error threshold is met, pause the campaign.
	count := p.errors.Add(1)
	if int(count) < p.m.cfg.MaxSendErrors {
		return
	}

	p.Stop(true)
	p.m.log.Printf("error count exceeded %d. pausing campaign %s", p.m.cfg.MaxSendErrors, p.camp.Name)
}

// Stop "marks" a campaign as stopped. It doesn't actually stop the processing
// of messages. That happens when every queued message in the campaign is processed,
// marking .wg, the waitgroup counter as done. That triggers cleanup().
func (p *pipe) Stop(withErrors bool) {
	// Already stopped.
	if !p.stopped.CompareAndSwap(false, true) {
		return
	}

	if withErrors {
		p.withErrors.Store(true)
	}

	close(p.stopCh)
}

// newMessage returns a campaign message while internally incrementing the
// number of messages in the pipe wait group so that the status of every
// message can be atomically tracked.
func (p *pipe) newMessage(s models.Subscriber) (CampaignMessage, error) {
	msg, err := p.m.NewCampaignMessage(p.camp, s)
	if err != nil {
		return msg, err
	}

	msg.pipe = p
	p.wg.Add(1)

	return msg, nil
}

func (p *pipe) stopOnStoreError(err error) {
	p.m.log.Printf("campaign %d: delivery persistence failed: %v", p.camp.ID, err)
	p.Stop(true)
}

// cleanup finishes the campaign and updates the campaign status in the DB
// and also triggers a notification to the admin. This only triggers once
// a pipe's wg counter is fully exhausted, draining all messages in its queue.
func (p *pipe) cleanup() {
	defer func() {
		p.m.pipesMut.Lock()
		delete(p.m.pipes, p.camp.ID)
		p.m.pipesMut.Unlock()
	}()

	// 所有工作线程退出后仍在 processing 的记录，不能推断为成功或失败。
	if err := p.m.store.RecoverDeliveries(p.camp.ID); err != nil {
		p.stopOnStoreError(err)
		return
	}

	// The campaign was auto-paused due to errors.
	if p.withErrors.Load() {
		if err := p.m.store.UpdateCampaignStatus(p.camp.ID, models.CampaignStatusPaused); err != nil {
			p.m.log.Printf("error updating campaign (%s) status to %s: %v", p.camp.Name, models.CampaignStatusPaused, err)
			return
		} else {
			p.m.log.Printf("set campaign (%s) to %s", p.camp.Name, models.CampaignStatusPaused)
		}

		_ = p.m.sendNotif(p.camp, models.CampaignStatusPaused, "Too many errors")
		return
	}

	// The campaign was manually stopped (pause, cancel).
	if p.stopped.Load() {
		p.m.log.Printf("stop processing campaign (%s)", p.camp.Name)
		return
	}

	// Campaign wasn't manually stopped and subscribers were naturally exhausted.
	// Fetch the up-to-date campaign status from the DB.
	c, err := p.m.store.GetCampaign(p.camp.ID)
	if err != nil {
		p.m.log.Printf("error fetching campaign (%s) for ending: %v", p.camp.Name, err)
		return
	}

	// If a running campaign has exhausted subscribers, it's finished.
	if c.Status == models.CampaignStatusRunning || c.Status == models.CampaignStatusScheduled {
		c.Status = models.CampaignStatusFinished
		if err := p.m.store.UpdateCampaignStatus(p.camp.ID, models.CampaignStatusFinished); err != nil {
			p.m.log.Printf("error finishing campaign (%s): %v", p.camp.Name, err)
			return
		} else {
			p.m.log.Printf("campaign (%s) finished", p.camp.Name)
		}
	} else {
		p.m.log.Printf("finish processing campaign (%s)", p.camp.Name)
	}

	// Notify admin.
	_ = p.m.sendNotif(c, c.Status, "")
}
