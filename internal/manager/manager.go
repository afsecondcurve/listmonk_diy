package manager

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"html/template"
	"log"
	"mime"
	"net/textproto"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"maps"

	"github.com/Masterminds/sprig/v3"
	"github.com/knadh/listmonk/internal/i18n"
	"github.com/knadh/listmonk/internal/notifs"
	"github.com/knadh/listmonk/internal/urlsign"
	"github.com/knadh/listmonk/models"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// attribInlineEmbed is the HTML attrib used to mark <img> tags whose source
// should be embedded as a multipart cid inline attachment.
const attribInlineEmbed = "data-embed"

var (
	reInlineImage = regexp.MustCompile(`(?is)<img\b[^>]*\b` + attribInlineEmbed + `\b[^>]*>`)
	reImgSrc      = regexp.MustCompile(`(?is)(\s)src\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

const (
	// BaseTPL is the name of the base template.
	BaseTPL = "base"

	// ContentTpl is the name of the compiled message.
	ContentTpl = "content"

	dummyUUID = "00000000-0000-0000-0000-000000000000"
)

type i18nReader interface {
	T(string) string
	Ts(string, ...string) string
	Tc(string, int) string
	FormatDate(time.Time, string) string
}

// tplI18n is a read-only abstraction over the i18n instance.
type tplI18n struct {
	Code, Name string
	i18nReader
}

// Store represents a data backend, such as a database,
// that provides subscriber and campaign records.
type Store interface {
	NextCampaigns(currentIDs []int64) ([]*models.Campaign, error)
	NextSubscribers(campID, lastFetchedID, limit int) ([]models.Subscriber, error)
	GetCampaign(campID int) (*models.Campaign, error)
	GetAttachment(mediaID int) (models.Attachment, error)
	GetInlineAttachmentByFilename(filename string) (models.Attachment, string, error)
	GetMediaURLByFilename(filename string) (string, error)
	UpdateCampaignStatus(campID int, status string) error
	ClaimDelivery(campID int, sub models.Subscriber, messageID, failure string) (bool, error)
	FinishDelivery(campID, subID int, status string, code int, reason string) error
	RecoverDeliveries(campID int) error
	CreateLink(url string) (string, error)
	BlocklistSubscriber(id int64) error
	DeleteSubscriber(id int64) error
}

// Messenger is an interface for a generic messaging backend,
// for instance, e-mail, SMS etc.
type Messenger interface {
	Name() string
	Push(models.Message) error
	Flush() error
	Close() error
}

// CampStats contains campaign stats like per minute send rate.
type CampStats struct {
	SendRate int
	Sent     int
}

// Manager handles the scheduling, processing, and queuing of campaigns
// and message pushes.
type Manager struct {
	cfg        Config
	store      Store
	i18n       *i18n.I18n
	urlSigner  *urlsign.Signer
	messengers map[string]Messenger
	fnNotify   func(subject string, data any) error
	log        *log.Logger

	// Campaigns that are currently running.
	pipes    map[int]*pipe
	pipesMut sync.RWMutex

	tpls    map[int]*models.Template
	tplsMut sync.RWMutex

	// Links generated using Track() are cached here so as to not query
	// the database for the link UUID for every message sent. This has to
	// be locked as it may be used externally when previewing campaigns.
	links    map[string]string
	linksMut sync.RWMutex

	nextPipes chan *pipe
	campMsgQ  chan CampaignMessage
	msgQ      chan models.Message

	// 保留原配置名。所有群发任务共用固定窗口，仅由 Run 串行处理批次时读写。
	// 按成功入队计数，不含试发、事务邮件和 SMTP 连接池内部的重试。
	slidingCount int
	slidingStart time.Time

	tplFuncs template.FuncMap
}

// CampaignMessage represents an instance of campaign message to be pushed out,
// specific to a subscriber, via the campaign's messenger.
type CampaignMessage struct {
	Campaign   *models.Campaign
	Subscriber models.Subscriber

	from       string
	to         string
	subject    string
	body       []byte
	altBody    []byte
	unsubURL   string
	linkExpiry time.Time
	headers    models.Headers

	pipe *pipe
}

// Config has parameters for configuring the manager.
type Config struct {
	// Number of subscribers to pull from the DB in a single iteration.
	BatchSize             int
	Concurrency           int
	MessageRate           int
	MaxSendErrors         int
	SlidingWindow         bool
	SlidingWindowDuration time.Duration
	SlidingWindowRate     int
	RequeueOnError        bool
	FromEmail             string
	IndividualTracking    bool
	DisableTracking       bool
	LinkTrackURL          string
	UnsubURL              string
	ManageURL             string
	OptinURL              string
	MessageURL            string
	ViewTrackURL          string
	ArchiveURL            string
	RootURL               string
	UnsubHeader           bool

	// Interval to scan the DB for active campaign checkpoints.
	ScanInterval time.Duration

	// ScanCampaigns indicates whether this instance of manager will scan the DB
	// for active campaigns and process them.
	// This can be used to run multiple instances of listmonk
	// (exposed to the internet, private etc.) where only one does campaign
	// processing while the others handle other kinds of traffic.
	ScanCampaigns bool
}

var pushTimeout = time.Second * 3

// New returns a new instance of Mailer.
func New(cfg Config, store Store, i *i18n.I18n, signer *urlsign.Signer, l *log.Logger) *Manager {
	if cfg.BatchSize < 1 {
		cfg.BatchSize = 1000
	}
	if cfg.Concurrency < 1 {
		cfg.Concurrency = 1
	}
	if cfg.MessageRate < 1 {
		cfg.MessageRate = 1
	}

	m := &Manager{
		cfg:       cfg,
		store:     store,
		i18n:      i,
		urlSigner: signer,
		fnNotify: func(subject string, data any) error {
			return notifs.NotifySystem(subject, notifs.TplCampaignStatus, data, nil)
		},
		log:          l,
		messengers:   make(map[string]Messenger),
		pipes:        make(map[int]*pipe),
		tpls:         make(map[int]*models.Template),
		links:        make(map[string]string),
		nextPipes:    make(chan *pipe, 1000),
		campMsgQ:     make(chan CampaignMessage, cfg.Concurrency*cfg.MessageRate*2),
		msgQ:         make(chan models.Message, cfg.Concurrency*cfg.MessageRate*2),
		slidingStart: time.Now(),
	}
	m.tplFuncs = m.makeGnericFuncMap()

	return m
}

// AddMessenger adds a Messenger messaging backend to the manager.
func (m *Manager) AddMessenger(msg Messenger) error {
	id := msg.Name()
	if _, ok := m.messengers[id]; ok {
		return fmt.Errorf("messenger '%s' is already loaded", id)
	}
	m.messengers[id] = msg

	return nil
}

// PushMessage pushes an arbitrary non-campaign Message to be sent out by the workers.
// It times out if the queue is busy.
func (m *Manager) PushMessage(msg models.Message) error {
	t := time.NewTicker(pushTimeout)
	defer t.Stop()

	select {
	case m.msgQ <- msg:
	case <-t.C:
		m.log.Printf("message push timed out: '%s'", msg.Subject)
		return errors.New("message push timed out")
	}

	return nil
}

// PushCampaignMessage pushes a campaign messages into a queue to be sent out by the workers.
// It times out if the queue is busy.
func (m *Manager) PushCampaignMessage(msg CampaignMessage) error {
	t := time.NewTicker(pushTimeout)
	defer t.Stop()

	// Load any media/attachments.
	if err := m.attachMedia(msg.Campaign); err != nil {
		return err
	}

	select {
	case m.campMsgQ <- msg:
	case <-t.C:
		m.log.Printf("message push timed out: '%s'", msg.Subject())
		return errors.New("message push timed out")
	}

	return nil
}

// HasMessenger checks if a given messenger is registered.
func (m *Manager) HasMessenger(id string) bool {
	_, ok := m.messengers[id]

	return ok
}

// IsSMTPMessenger 只允许支持邮件头的实际 SMTP 通道使用个人回复地址。
func (m *Manager) IsSMTPMessenger(id string) bool {
	_, ok := m.messengers[id].(interface{ SMTPDelivery() })
	return ok
}

// HasRunningCampaigns checks if there are any active campaigns.
func (m *Manager) HasRunningCampaigns() bool {
	m.pipesMut.Lock()
	defer m.pipesMut.Unlock()

	return len(m.pipes) > 0
}

// GetCampaignStats returns campaign statistics.
func (m *Manager) GetCampaignStats(id int) CampStats {
	stats := CampStats{}

	m.pipesMut.Lock()
	if c, ok := m.pipes[id]; ok {
		stats.SendRate = int(c.rate.Rate())
		stats.Sent = int(c.totalSent.Load())
	}
	m.pipesMut.Unlock()

	return stats
}

// Run is a blocking function (that should be invoked as a goroutine)
// that scans the data source at regular intervals for pending campaigns,
// and queues them for processing. The process queue fetches batches of
// subscribers and pushes messages to them for each queued campaign
// until all subscribers are exhausted, at which point, a campaign is marked
// as "finished".
func (m *Manager) Run() {
	if m.cfg.ScanCampaigns {
		// Periodically scan campaigns and push running campaigns to nextPipes
		// to fetch subscribers from the campaign.
		go m.scanCampaigns(m.cfg.ScanInterval)
	}

	// Spawn N message workers.
	for i := 0; i < m.cfg.Concurrency; i++ {
		go m.worker()
	}

	// Indefinitely wait on the pipe queue to fetch the next set of subscribers
	// for any active campaigns.
	for p := range m.nextPipes {
		has, err := p.NextSubscribers()
		if err != nil {
			m.log.Printf("error processing campaign batch (%s): %v", p.camp.Name, err)

			// If the batch fails, stop the pipe and release it so that it doesn't hang forever.
			// The cleanup() records the state in DB and scanCampaigns() picks it up at a later point.
			p.Stop(false)
			p.wg.Done()
			continue
		}

		if has {
			// There are more subscribers to fetch. Queue again.
			select {
			case m.nextPipes <- p:
			default:
				// If the queue is full for any reason, stop the pipe and release it.
				// The cleanup() records the state in DB and scanCampaigns() picks it up
				// at a later point.
				p.Stop(false)
				p.wg.Done()
			}
		} else {
			// The pipe is created with a +1 on the waitgroup pseudo counter
			// so that it immediately waits. Subsequently, every message created
			// is incremented in the counter in pipe.newMessage(), and when it's'
			// processed (or ignored when a campaign is paused or cancelled),
			// the count is's reduced in worker().
			//
			// This marks down the original non-message +1, causing the waitgroup
			// to be released and the pipe to end, triggering the pg.Wait()
			// in newPipe() that calls pipe.cleanup().
			p.wg.Done()
		}
	}
}

// CacheTpl caches a template for ad-hoc use. This is currently only used by tx templates.
func (m *Manager) CacheTpl(id int, tpl *models.Template) {
	if body, atts := m.ApplyInlineImages(tpl.Body); len(atts) > 0 {
		tpl.Body = body
		tpl.Attachments = atts
		if err := tpl.Compile(m.GenericTemplateFuncs()); err != nil {
			m.log.Printf("error recompiling tx template %d after inline image: %v", id, err)
			return
		}
	}

	m.tplsMut.Lock()
	// 多个请求可能以不同顺序完成编译，不允许旧快照覆盖新缓存。
	if old := m.tpls[id]; old == nil || old.Version <= tpl.Version {
		m.tpls[id] = tpl
	}
	m.tplsMut.Unlock()
}

// DeleteTpl deletes a cached template.
func (m *Manager) DeleteTpl(id int) {
	m.tplsMut.Lock()
	delete(m.tpls, id)
	m.tplsMut.Unlock()
}

// GetTpl returns a cached template.
func (m *Manager) GetTpl(id int) (*models.Template, error) {
	m.tplsMut.RLock()
	tpl, ok := m.tpls[id]
	m.tplsMut.RUnlock()

	if !ok {
		return nil, fmt.Errorf("template %d not found", id)
	}

	return tpl, nil
}

// TemplateFuncs returns the template functions to be applied into
// compiled campaign templates.
func (m *Manager) TemplateFuncs(c *models.Campaign, opts ...models.CampOpt) template.FuncMap {
	f := template.FuncMap{
		"TrackLink": func(url string, msg *CampaignMessage) string {
			if m.cfg.DisableTracking {
				return url
			}

			subUUID := msg.Subscriber.UUID
			if !m.cfg.IndividualTracking {
				subUUID = dummyUUID
			}

			return m.trackLink(url, msg.Campaign.UUID, subUUID)
		},
		"TrackView": func(msg *CampaignMessage) template.HTML {
			if m.cfg.DisableTracking {
				return template.HTML("")
			}

			subUUID := msg.Subscriber.UUID
			if !m.cfg.IndividualTracking {
				subUUID = dummyUUID
			}

			// Use a 1x1 invisible tracking pixel with explicit dimensions and CSS
			// visibility properties for better anti-spam filter compatibility.
			return template.HTML(fmt.Sprintf(`<img src="%s" width="1" height="1" style="display:none;max-height:0;max-width:0;opacity:0" alt="">`,
				fmt.Sprintf(m.cfg.ViewTrackURL, msg.Campaign.UUID, subUUID)))
		},
		"UnsubscribeURL": func(msg *CampaignMessage) string {
			return msg.unsubURL
		},
		"ManageURL": func(msg *CampaignMessage) string {
			return m.urlSigner.Sign(fmt.Sprintf(m.cfg.ManageURL, msg.Campaign.UUID, msg.Subscriber.UUID), msg.linkExpiry)
		},
		"OptinURL": func(msg *CampaignMessage, query ...string) string {
			var q string
			if len(query) > 0 {
				q = html.UnescapeString(query[0])
			} else if m.urlSigner.Enabled() {
				lists := url.Values{}
				for _, uuid := range msg.Campaign.ListUUIDs {
					lists.Add("l", uuid)
				}
				q = lists.Encode()
				if q == "" {
					return ""
				}
			}

			return m.urlSigner.Sign(fmt.Sprintf(m.cfg.OptinURL, msg.Subscriber.UUID, q), msg.linkExpiry)
		},
		"MessageURL": func(msg *CampaignMessage) string {
			return m.urlSigner.Sign(fmt.Sprintf(m.cfg.MessageURL, c.UUID, msg.Subscriber.UUID), msg.linkExpiry)
		},
		"ArchiveURL": func() string {
			return m.cfg.ArchiveURL
		},
		"RootURL": func() string {
			return m.cfg.RootURL
		},
	}

	// 预览不能调用 trackLink 创建记录，或生成可操作的个人链接。
	if slices.Contains(opts, models.CampPreview) {
		f["TrackLink"] = func(string, *CampaignMessage) string { return "#" }
		f["TrackView"] = func(*CampaignMessage) template.HTML { return "" }
		for _, name := range []string{"UnsubscribeURL", "ManageURL", "OptinURL", "MessageURL"} {
			f[name] = func(*CampaignMessage, ...string) string { return "#" }
		}
	}
	maps.Copy(f, m.GenericTemplateFuncs(opts...))

	return f
}

func (m *Manager) GenericTemplateFuncs(opts ...models.CampOpt) template.FuncMap {
	// Campaign is in preview mode. Override the func.
	if slices.Contains(opts, models.CampPreview) {
		f := maps.Clone(m.tplFuncs)
		f["IsPreview"] = func() bool { return true }

		return f
	}

	return m.tplFuncs
}

// StopCampaign marks a running campaign as stopped so that all its queued messages are ignored.
func (m *Manager) StopCampaign(id int) {
	m.pipesMut.RLock()
	if p, ok := m.pipes[id]; ok {
		p.Stop(false)
	}
	m.pipesMut.RUnlock()
}

// Close closes and exits the campaign manager.
func (m *Manager) Close() {
	close(m.nextPipes)
	close(m.msgQ)
}

// scanCampaigns is a blocking function that periodically scans the data source
// for campaigns to process and dispatches them to the manager. It feeds campaigns
// into nextPipes.
func (m *Manager) scanCampaigns(tick time.Duration) {
	t := time.NewTicker(tick)
	defer t.Stop()

	// Periodically scan the data source for campaigns to process.
	for range t.C {
		campaigns, err := m.nextCampaigns()
		if err != nil {
			m.log.Printf("error fetching campaigns: %v", err)
			continue
		}

		for _, c := range campaigns {
			// Create a new pipe that'll handle this campaign's states.
			p, err := m.newPipe(c)
			if err != nil {
				m.log.Printf("error processing campaign (%s): %v", c.Name, err)
				continue
			}
			m.log.Printf("start processing campaign (%s)", c.Name)

			// If subscriber processing is busy, move on. Blocking and waiting
			// can end up in a race condition where the waiting campaign's
			// state in the data source has changed.
			select {
			case m.nextPipes <- p:
			default:
				// If the queue is full for any reason, stop the pipe and release it.
				// The cleanup() records the state in DB and scanCampaigns() picks it up
				// at a later point.
				p.Stop(false)
				p.wg.Done()
			}
		}
	}
}

// worker is a blocking function that perpetually listents to events (message) on different
// queues and processes them.
func (m *Manager) worker() {
	// Counter to keep track of the message / sec rate limit.
	numMsg := 0
	for {
		select {
		// Campaign message.
		case msg, ok := <-m.campMsgQ:
			if !ok {
				return
			}

			// If the campaign has ended or stopped, ignore the message.
			if msg.pipe != nil && msg.pipe.stopped.Load() {
				// Reduce the message counter on the pipe.
				msg.pipe.wg.Done()
				continue
			}

			// Pause on hitting the message rate.
			if numMsg >= m.cfg.MessageRate {
				time.Sleep(time.Second)
				numMsg = 0
			}
			numMsg++

			// Outgoing message.
			out := models.Message{
				From:        msg.from,
				To:          []string{msg.to},
				Subject:     msg.subject,
				ContentType: msg.Campaign.ContentType,
				Body:        msg.body,
				AltBody:     msg.altBody,
				Subscriber:  msg.Subscriber,
				Campaign:    msg.Campaign,
				Attachments: msg.Campaign.Attachments,
			}

			h := textproto.MIMEHeader{}
			h.Set(models.EmailHeaderCampaignUUID, msg.Campaign.UUID)
			h.Set(models.EmailHeaderSubscriberUUID, msg.Subscriber.UUID)

			// Attach List-Unsubscribe headers?
			if m.cfg.UnsubHeader {
				h.Set("List-Unsubscribe-Post", "List-Unsubscribe=One-Click")
				h.Set("List-Unsubscribe", `<`+msg.unsubURL+`>`)
			}

			// Attach any custom headers.
			for _, set := range msg.headers {
				for hdr, val := range set {
					h.Add(hdr, val)
				}
			}

			// Set the headers.
			out.Headers = h

			// 测试邮件不属于正式投递。正式任务须在限速等待之后、通道调用之前持久化领取。
			if msg.pipe != nil {
				if msg.pipe.stopped.Load() {
					msg.pipe.wg.Done()
					continue
				}
				var messageID string
				if m.IsSMTPMessenger(msg.Campaign.Messenger) {
					id, err := deliveryMessageID(msg.from)
					if err != nil {
						msg.pipe.stopOnStoreError(err)
						msg.pipe.wg.Done()
						continue
					}
					messageID = id
					h.Set("Message-ID", id)
				}
				claimed, err := m.store.ClaimDelivery(msg.Campaign.ID, msg.Subscriber, messageID, "")
				if err != nil || !claimed {
					if err != nil {
						msg.pipe.stopOnStoreError(err)
					}
					msg.pipe.wg.Done()
					continue
				}
			}
			// Push the message to the messenger.
			err := m.messengers[msg.Campaign.Messenger].Push(out)
			if err != nil {
				m.log.Printf("error sending message in campaign %s: subscriber %d: %v", msg.Campaign.Name, msg.Subscriber.ID, err)
			}

			// Increment the send rate or the error counter if there was an error.
			if msg.pipe != nil {
				status, code, reason := deliveryResult(err)
				if finErr := m.store.FinishDelivery(msg.Campaign.ID, msg.Subscriber.ID, status, code, reason); finErr != nil {
					// 远端可能已接受，写库失败时暂停，绝不能重新调用 Push。
					msg.pipe.stopOnStoreError(finErr)
				} else if err != nil {
					// Call the error callback, which keeps track of the error count
					// and stops the campaign if the error count exceeds the threshold.
					msg.pipe.OnError()
				} else {
					msg.pipe.rate.Incr(1)
					msg.pipe.totalSent.Add(1)
				}
				msg.pipe.wg.Done()
			}

		// Arbitrary message.
		case msg, ok := <-m.msgQ:
			if !ok {
				return
			}

			// Push the message to the messenger.
			if err := m.messengers[msg.Messenger].Push(msg); err != nil {
				m.log.Printf("error sending message '%s': %v", msg.Subject, err)
			}
		}
	}
}

// nextCampaigns 只扫描未在本进程运行的任务，计数已在逐封完成时提交。
func (m *Manager) nextCampaigns() ([]*models.Campaign, error) {
	m.pipesMut.RLock()
	ids := make([]int64, 0, len(m.pipes))
	for _, p := range m.pipes {
		ids = append(ids, int64(p.camp.ID))
	}
	m.pipesMut.RUnlock()
	return m.store.NextCampaigns(ids)
}

// trackLink register a URL and return its UUID to be used in message templates
// for tracking links.
func (m *Manager) trackLink(url, campUUID, subUUID string) string {
	if m.cfg.DisableTracking {
		return url
	}

	url = strings.ReplaceAll(url, "&amp;", "&")

	m.linksMut.RLock()
	if uu, ok := m.links[url]; ok {
		m.linksMut.RUnlock()
		return fmt.Sprintf(m.cfg.LinkTrackURL, uu, campUUID, subUUID)
	}
	m.linksMut.RUnlock()

	// Register link.
	uu, err := m.store.CreateLink(url)
	if err != nil {
		m.log.Printf("error registering tracking for link '%s': %v", url, err)

		// If the registration fails, fail over to the original URL.
		return url
	}

	m.linksMut.Lock()
	m.links[url] = uu
	m.linksMut.Unlock()

	return fmt.Sprintf(m.cfg.LinkTrackURL, uu, campUUID, subUUID)
}

// sendNotif sends a notification to registered admin e-mails.
func (m *Manager) sendNotif(c *models.Campaign, status, reason string) error {
	var (
		subject = fmt.Sprintf("%s: %s", cases.Title(language.Und).String(status), c.Name)
		data    = map[string]any{
			"ID":     c.ID,
			"Name":   c.Name,
			"Status": status,
			"Sent":   c.Sent,
			"ToSend": c.ToSend,
			"Reason": reason,
		}
	)

	return m.fnNotify(subject, data)
}

// makeGnericFuncMap returns a generic template func map with custom template
// functions and sprig template functions.
func (m *Manager) makeGnericFuncMap() template.FuncMap {
	funcs := template.FuncMap{
		"IsPreview": func() bool { return false },
		"Date": func(layout string) string {
			if layout == "" {
				layout = time.ANSIC
			}
			return time.Now().Format(layout)
		},
		"L": func() tplI18n {
			return tplI18n{
				Code:       m.i18n.Code,
				Name:       m.i18n.Name,
				i18nReader: m.i18n,
			}
		},
		"Safe": func(safeHTML string) template.HTML {
			return template.HTML(safeHTML)
		},
	}

	// Copy spring functions.
	sprigFuncs := sprig.GenericFuncMap()
	delete(sprigFuncs, "env")
	delete(sprigFuncs, "expandenv")
	delete(sprigFuncs, "getHostByName")

	maps.Copy(funcs, sprigFuncs)

	return funcs
}

// attachMedia loads any media/attachments from the media store and attaches
// the byte blobs to the campaign. Inline attachments are skipped as they're
// loaded earlier by LoadInlineImages().
func (m *Manager) attachMedia(c *models.Campaign) error {
	// Already loaded if any non-inline attachment is present.
	for _, a := range c.Attachments {
		if !a.IsInline {
			return nil
		}
	}

	for _, mid := range []int64(c.MediaIDs) {
		a, err := m.store.GetAttachment(int(mid))
		if err != nil {
			return fmt.Errorf("error fetching attachment %d on campaign %s: %v", mid, c.Name, err)
		}
		c.Attachments = append(c.Attachments, a)
	}

	return nil
}

// LoadInlineImages resolves any <img ... data-embed ...> tags in the campaign
// body and template body one time before CompileTemplate.
func (m *Manager) LoadInlineImages(c *models.Campaign) error {
	if c.ContentType == models.CampaignContentTypePlain {
		return nil
	}

	cidCache := make(map[string]string)
	body, atts := m.applyInlineImages(c.Body, cidCache)
	c.Body = body

	tplBody, tplAtts := m.applyInlineImages(c.TemplateBody, cidCache)
	c.TemplateBody = tplBody
	atts = append(atts, tplAtts...)

	c.Attachments = append(c.Attachments, atts...)
	return nil
}

// ApplyInlineImages scans body for <img ... data-embed ...> tags, resolves
// each unique src filename to a media item, attaches it as an inline part, and
// rewrites the matched img src to cid.
func (m *Manager) ApplyInlineImages(body string) (string, []models.Attachment) {
	return m.applyInlineImages(body, make(map[string]string))
}

func (m *Manager) applyInlineImages(body string, cache map[string]string) (string, []models.Attachment) {
	if !strings.Contains(body, attribInlineEmbed) {
		return body, nil
	}

	var atts []models.Attachment
	out := reInlineImage.ReplaceAllStringFunc(body, func(tag string) string {
		src := extractSrc(tag)
		if src == "" || strings.HasPrefix(strings.ToLower(src), "cid:") {
			return tag
		}

		fname := filenameFromSrc(src)
		if fname == "" {
			return tag
		}

		cid, ok := cache[src]
		if !ok {
			if a, c, err := m.store.GetInlineAttachmentByFilename(fname); err == nil {
				atts = append(atts, a)
				cid = c
			} else {
				m.log.Printf("inline image %q not embedded: %v", src, err)
			}
			cache[src] = cid
		}
		if cid == "" {
			return tag
		}
		return reImgSrc.ReplaceAllString(tag, `${1}src="cid:`+cid+`"`)
	})

	return out, atts
}

// ApplyArchiveImages resolves any <img ... data-embed ...> tags in the campaign
// body and template body to public media URLs. The archive is rendered as a
// standalone HTML page and not a MIME message, so cid: cannot resolve there.
func (m *Manager) ApplyArchiveImages(c *models.Campaign) {
	if c.ContentType == models.CampaignContentTypePlain {
		return
	}

	cache := make(map[string]string)
	c.Body = m.applyArchiveImages(c.Body, cache)
	c.TemplateBody = m.applyArchiveImages(c.TemplateBody, cache)
}

func (m *Manager) applyArchiveImages(body string, cache map[string]string) string {
	if !strings.Contains(body, attribInlineEmbed) {
		return body
	}

	return reInlineImage.ReplaceAllStringFunc(body, func(tag string) string {
		src := extractSrc(tag)
		if src == "" || strings.HasPrefix(strings.ToLower(src), "cid:") {
			return tag
		}

		fname := filenameFromSrc(src)
		if fname == "" {
			return tag
		}

		u, ok := cache[src]
		if !ok {
			s, err := m.store.GetMediaURLByFilename(fname)
			if err != nil {
				m.log.Printf("archive image %q not resolved: %v", src, err)
			}
			u = s
			cache[src] = u
		}
		if u == "" {
			return tag
		}
		return reImgSrc.ReplaceAllString(tag, `${1}src="`+u+`"`)
	})
}

// MakeContentID returns a standard `Content-ID` value (without  the angle brackets).
func MakeContentID(key string) string {
	sum := sha1.Sum([]byte(key))
	return hex.EncodeToString(sum[:8]) + "@email"
}

// filenameFromSrc extracts a media filename from an <img src> value (ignoring
// any URLs and just capturing the filename.
func filenameFromSrc(src string) string {
	if src == "" {
		return ""
	}
	p := src
	if u, err := url.Parse(src); err == nil && u.Path != "" {
		p = u.Path
	}
	return path.Base(p)
}

// MakeAttachmentHeader returns a textproto.MIMEHeader for an email
// attachment. Default encoding is base64  and contentType is application/octet-stream.
func MakeAttachmentHeader(filename, encoding, contentType string) textproto.MIMEHeader {
	return makeAttachmentHeader("attachment", filename, encoding, contentType, "")
}

// MakeInlineAttachmentHeader returns a textproto.MIMEHeader for an inline
// image attachment referenced from the HTML body via a cid URL.
func MakeInlineAttachmentHeader(filename, encoding, contentType, contentID string) textproto.MIMEHeader {
	return makeAttachmentHeader("inline", filename, encoding, contentType, contentID)
}

func makeAttachmentHeader(disposition, filename, encoding, contentType, contentID string) textproto.MIMEHeader {
	if encoding == "" {
		encoding = "base64"
	}

	// Preserve existing MIME properties before adding the filename.
	contentType, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.Contains(contentType, "/") {
		contentType = "application/octet-stream"
		params = make(map[string]string)
	}
	params["name"] = filename

	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": filename}))
	h.Set("Content-Type", mime.FormatMediaType(contentType, params))
	h.Set("Content-Transfer-Encoding", encoding)
	if contentID != "" {
		h.Set("Content-ID", "<"+contentID+">")
	}
	return h
}

func extractSrc(tag string) string {
	m := reImgSrc.FindStringSubmatch(tag)
	if len(m) == 0 {
		return ""
	}
	if m[2] != "" {
		return m[2]
	}
	return m[3]
}
