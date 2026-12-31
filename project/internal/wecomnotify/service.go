// Package wecomnotify sends optional, best-effort operations notifications.
package wecomnotify

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"ai-drama-studio-server/internal/aicostcatalog"
	"ai-drama-studio-server/internal/hostmetrics"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/opsstats"
	"crypto/md5" // WeCom requires an MD5 checksum for image messages.
	"unicode"
)

var businessZone = time.FixedZone("UTC+8", 8*3600)

type message struct {
	Text string
	PNG  []byte
}

type alertState struct {
	started  time.Time
	lastSent time.Time
	alerted  bool
}

type Service struct {
	publicationLookup func(context.Context, string, []string) (map[string]bool, error)
	webhook           string
	client            *http.Client
	log               *slog.Logger
	queue             chan message
	mu                sync.Mutex
	snapshot          opsstats.NotificationSnapshot
	lastDaily         string
	aicostIDs         map[string]bool
	aicostPrices      map[string]string
	alerts            map[string]*alertState
	node              string
	host              *hostmetrics.Sampler
}

// WithPublicationLookup adds publication status to catalog notifications.
func (s *Service) WithPublicationLookup(lookup func(context.Context, string, []string) (map[string]bool, error)) {
	s.publicationLookup = lookup
}

// New returns nil when disabled. The webhook must never appear in logs.
func New(raw string, enabled bool, log *slog.Logger, host *hostmetrics.Sampler) (*Service, error) {
	if !enabled {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "qyapi.weixin.qq.com" || u.Path != "/cgi-bin/webhook/send" || u.Query().Get("key") == "" || u.User != nil {
		return nil, errors.New("invalid WeCom webhook configuration")
	}
	node, _ := os.Hostname()
	return &Service{webhook: raw, client: &http.Client{Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		log: log, queue: make(chan message, 32), aicostIDs: nil, alerts: map[string]*alertState{}, node: node, host: host}, nil
}

func (s *Service) enqueue(m message) bool {
	select {
	case s.queue <- m:
		return true
	default:
		s.log.Warn("WeCom notification queue full", "kind", "notification")
		return false
	}
}

// ObservePayment is called only after a newly paid order and wallet credit commit.
func (s *Service) ObservePayment(username string, amountFen int64, paidAt time.Time) {
	s.enqueue(message{Text: fmt.Sprintf("💰 用户充值成功\n━━━━━━━━━━━━\n用户　%s\n金额　¥%d.%02d\n方式　微信支付\n时间　%s",
		cleanName(username), amountFen/100, amountFen%100, paidAt.In(businessZone).Format("2006-01-02 15:04:05"))})
}

func (s *Service) ObserveStats(snapshot opsstats.NotificationSnapshot) {
	s.mu.Lock()
	s.snapshot = snapshot
	s.mu.Unlock()
}

// Run owns outbound I/O. An ambiguous network failure is never replayed.
func (s *Service) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-s.queue:
			if !s.send(ctx, map[string]any{"msgtype": "text", "text": map[string]string{"content": m.Text}}) {
				continue
			}
			if len(m.PNG) > 0 {
				sum := md5.Sum(m.PNG)
				s.send(ctx, map[string]any{"msgtype": "image", "image": map[string]string{
					"base64": base64.StdEncoding.EncodeToString(m.PNG), "md5": fmt.Sprintf("%x", sum[:])}})
			}
		}
	}
}

func (s *Service) send(ctx context.Context, payload any) bool {
	return s.sendAttempts(ctx, payload, 3)
}

func (s *Service) sendAttempts(ctx context.Context, payload any, attempts int) bool {
	body, _ := json.Marshal(payload)
	// Retry only an explicit rate limit response. Network failures may have
	// been accepted remotely, so replaying them could duplicate messages.
	for attempt := 0; attempt < attempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.webhook, bytes.NewReader(body))
		if err != nil {
			return false
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := s.client.Do(req)
		if err != nil {
			s.log.Warn("WeCom delivery outcome unknown")
			return false
		}
		var reply struct {
			ErrCode *int `json:"errcode"`
		}
		err = json.NewDecoder(http.MaxBytesReader(nil, res.Body, 8192)).Decode(&reply)
		res.Body.Close()
		if err == nil && res.StatusCode == 200 && reply.ErrCode != nil && *reply.ErrCode == 0 {
			return true
		}
		if res.StatusCode != 429 || attempt == attempts-1 {
			s.log.Warn("WeCom delivery failed", "http_status", res.StatusCode)
			return false
		}
		timer := time.NewTimer(time.Duration(attempt+1) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
	return false
}

func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	r := []rune(s)
	if len(r) > 100 {
		r = r[:100]
	}
	return string(r)
}

// ObserveAICost compares successful visible candidates. Missing candidates
// alone do not prove removal, and this feed contains no price evidence.
func (s *Service) ObserveAICost(snapshot aicostcatalog.Snapshot) {
	next := make(map[string]bool, len(snapshot.Candidates))
	for _, c := range snapshot.Candidates {
		next[c.ModelID] = true
	}
	prices := models.AICostNotificationPrices(snapshot.Catalog, next)
	s.mu.Lock()
	var added []string
	var changed []string
	if s.aicostIDs != nil {
		for id, price := range prices {
			if old, ok := s.aicostPrices[id]; ok && old != price {
				changed = append(changed, cleanName(id)+"  目录参考价 "+cleanName(old)+" → "+cleanName(price))
			}
		}
		for id := range next {
			if !s.aicostIDs[id] {
				added = append(added, id)
			}
		}
	}
	s.aicostIDs = next
	s.aicostPrices = prices
	s.mu.Unlock()
	sort.Strings(added)
	changes := make([]string, 0, len(added)+len(changed))
	for _, id := range added {
		changes = append(changes, cleanName(id)+"  新增")
	}
	changes = append(changes, changed...)
	if len(changes) > 0 {
		s.catalogMessage("AICost", snapshot.ObservedAt, changes)
	}
}

func priceText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "未提供"
	}
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return "未提供"
	}
	return cleanName(compact.String())
}

func (s *Service) ObserveXiaoxiao(result models.XiaoxiaoModelIDs) {
	var lines []string
	for _, c := range result.Changes {
		switch c.Kind {
		case "added":
			lines = append(lines, cleanName(c.ModelID)+"  新增")
		case "removed":
			lines = append(lines, cleanName(c.ModelID)+"  上游目录移除")
		case "changed":
			for _, f := range c.Fields {
				if f.Field == "pricing_cny" {
					lines = append(lines, cleanName(c.ModelID)+"  价格 "+priceText(f.Before)+" → "+priceText(f.After))
					break
				}
			}
		}
	}
	if len(lines) > 0 {
		s.catalogMessage("笑笑", time.Now(), lines)
	}
}

func (s *Service) catalogMessage(channel string, at time.Time, lines []string) {
	if s.publicationLookup != nil {
		ids := make([]string, 0, len(lines))
		for _, line := range lines {
			id, _, _ := strings.Cut(line, "  ")
			ids = append(ids, id)
		}
		scope := models.AICostCatalogScope
		if channel == "笑笑" {
			scope = models.XiaoxiaoCatalogScope
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		published, err := s.publicationLookup(ctx, scope, ids)
		cancel()
		if err != nil {
			s.log.Warn("WeCom publication status unavailable")
		} else {
			for i, line := range lines {
				id, rest, found := strings.Cut(line, "  ")
				if found && published[id] {
					lines[i] = id + "（已上架）  " + rest
				}
			}
		}
	}
	sort.Strings(lines)
	var b strings.Builder
	fmt.Fprintf(&b, "🔔 禹创工坊 · 模型更新\n━━━━━━━━━━━━\n渠道　%s\n变更　%d 个\n\n", channel, len(lines))
	for i, line := range lines {
		if i >= 10 {
			fmt.Fprintf(&b, "其余 %d 个请查看运营后台\n", len(lines)-i)
			break
		}
		fmt.Fprintln(&b, line)
	}
	fmt.Fprintf(&b, "\n同步时间　%s", at.In(businessZone).Format("15:04"))
	s.enqueue(message{Text: b.String()})
}

func FormatDaily(snapshot opsstats.NotificationSnapshot) (string, bool) {
	date := snapshot.GeneratedAt.In(businessZone).Format("2006-01-02")
	for _, day := range snapshot.Days {
		if day.Date != date {
			continue
		}
		money := func(v *string) string {
			if v == nil {
				return "待核实"
			}
			return "¥" + *v
		}
		// The source uses decimal strings. Keep precision in the projection
		// and format only the message for display.
		formatMoney := func(v *string) string {
			if v == nil {
				return money(v)
			}
			var n float64
			if _, err := fmt.Sscan(*v, &n); err != nil {
				return "待核实"
			}
			return fmt.Sprintf("¥%.2f", n)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "📊 禹创工坊 · 今日运营\n━━━━━━━━━━━━\n日期　%s\n\n👥 活跃用户　%d 人\n💰 已核实利润　%s\n💸 已核实上游成本　%s\n📈 模型调用　%d 次\n❌ 失败任务　%d 次\n", day.Date, day.ActiveUsers, formatMoney(day.Profit), formatMoney(day.Cost), day.Calls, day.Failed)
		if day.NewUsers != nil {
			// Place registrations beside activity in the same daily summary.
			text := b.String()
			b.Reset()
			b.WriteString(strings.Replace(text, "👥 活跃用户", fmt.Sprintf("🆕 新增用户　%d 人\n👥 活跃用户", *day.NewUsers), 1))
		}
		if day.Recharge != nil {
			fmt.Fprintf(&b, "💳 充值次数　%d 次\n💰 充值金额　¥%d.%02d\n", day.Recharge.Count, day.Recharge.AmountFen/100, day.Recharge.AmountFen%100)
		}
		if day.Coverage != nil && *day.Coverage < 1 {
			fmt.Fprintf(&b, "利润核实覆盖率　%.1f%%\n", *day.Coverage*100)
		}
		if day.TopFailedCount > 0 {
			fmt.Fprintf(&b, "\n失败最多　%s（%d 次）\n", cleanName(day.TopFailedModel), day.TopFailedCount)
		}
		fmt.Fprintf(&b, "\n统计截至　%s", snapshot.GeneratedAt.In(businessZone).Format("15:04"))
		return b.String(), true
	}
	return "", false
}

// Tick samples the local node even when no operator has the overview open.
func (s *Service) Tick(ctx context.Context) {
	if s.host == nil {
		return
	}
	sample := s.host.Sample(ctx)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, metric := range []struct {
		name     string
		value    *float64
		duration time.Duration
	}{
		{"CPU 使用率", sample.CPUPercent, 10 * time.Minute},
		{"内存使用率", sample.MemoryPercent, 10 * time.Minute},
		{"磁盘使用率", sample.DiskPercent, 0},
	} {
		state := s.alerts[metric.name]
		if state == nil {
			state = &alertState{}
			s.alerts[metric.name] = state
		}
		if metric.value == nil {
			if !state.alerted {
				state.started = time.Time{}
			}
			continue
		}
		if *metric.value > 85 {
			if state.started.IsZero() {
				state.started = now
			}
			if now.Sub(state.started) >= metric.duration && (!state.alerted || now.Sub(state.lastSent) >= 30*time.Minute) {
				if s.enqueue(message{Text: fmt.Sprintf("⚠️ 禹创工坊 · 系统告警\n━━━━━━━━━━━━\n节点　%s\n%s　%.1f%%\n告警阈值　85%%\n持续时间　%d 分钟\n告警时间　%s", cleanName(s.node), metric.name, *metric.value, int(now.Sub(state.started).Minutes()), now.In(businessZone).Format("15:04"))}) {
					state.alerted = true
					state.lastSent = now
				}
			}
		} else {
			if state.alerted {
				s.enqueue(message{Text: fmt.Sprintf("✅ 禹创工坊 · 系统恢复\n━━━━━━━━━━━━\n节点　%s\n%s　%.1f%%\n恢复时间　%s", cleanName(s.node), metric.name, *metric.value, now.In(businessZone).Format("15:04"))})
			}
			*state = alertState{}
		}
	}
	local := now.In(businessZone)
	date := local.Format("2006-01-02")
	if local.Hour() == 21 && local.Minute() < 30 && s.lastDaily != date && !s.snapshot.GeneratedAt.IsZero() &&
		s.snapshot.GeneratedAt.In(businessZone).Format("2006-01-02") == date &&
		s.snapshot.GeneratedAt.In(businessZone).Hour() == 21 {
		if text, ok := FormatDaily(s.snapshot); ok {
			if s.enqueue(message{Text: text, PNG: TrendPNG(s.snapshot.Days)}) {
				s.lastDaily = date
			}
		}
	}
}
