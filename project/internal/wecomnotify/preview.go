package wecomnotify

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"fmt"
	"time"

	"ai-drama-studio-server/internal/opsstats"
)

// SendPreview sends each sample once. It deliberately has no retry path.
func (s *Service) SendPreview(ctx context.Context) error {
	now := time.Now().In(businessZone)
	profits := []string{"120.50", "180.20", "156.30", "240.80", "290.40", "310.15", "386.52"}
	days := make([]opsstats.NotificationDay, 7)
	for i := range days {
		profit := profits[i]
		cost := "832.10"
		days[i] = opsstats.NotificationDay{Date: now.AddDate(0, 0, i-6).Format("2006-01-02"),
			ActiveUsers: int64(72 + i*9), Calls: int64(1420 + i*308), Failed: int64(12 + i*5),
			Profit: &profit, Cost: &cost}
	}
	days[6].ActiveUsers = 126
	days[6].Calls = 3268
	days[6].Failed = 42
	days[6].TopFailedModel = "model-a"
	days[6].TopFailedCount = 18
	daily, _ := FormatDaily(opsstats.NotificationSnapshot{GeneratedAt: now, Days: days})
	texts := []string{
		"【测试消息】\n" + daily,
		"【测试消息】\n🔔 AI Drama · 模型更新\n━━━━━━━━━━━━\n渠道　AICost\n变更　3 个\n\nmodel-a　新增文本模型\nmodel-b　新增图片模型\nmodel-c　¥0.08 → ¥0.06 / 次\n\n同步时间　" + now.Format("15:04"),
		"【测试消息】\n⚠️ AI Drama · 系统告警\n━━━━━━━━━━━━\n节点　API-01\nCPU 使用率　91%\n告警阈值　85%\n持续时间　10 分钟\n告警时间　" + now.Format("15:04"),
	}
	for i, text := range texts {
		if !s.sendAttempts(ctx, map[string]any{"msgtype": "text", "text": map[string]string{"content": text}}, 1) {
			return fmt.Errorf("preview text %d failed or outcome unknown; not retried", i+1)
		}
		if i == 0 {
			png := TrendPNG(days)
			if len(png) == 0 {
				return fmt.Errorf("preview chart generation failed")
			}
			// Use the same image encoding as production delivery.
			if !s.sendPreviewImage(ctx, png) {
				return fmt.Errorf("preview image failed or outcome unknown; not retried")
			}
		}
	}
	return nil
}

func (s *Service) sendPreviewImage(ctx context.Context, data []byte) bool {
	sum := md5.Sum(data)
	return s.sendAttempts(ctx, map[string]any{"msgtype": "image", "image": map[string]string{
		"base64": base64.StdEncoding.EncodeToString(data), "md5": fmt.Sprintf("%x", sum[:])}}, 1)
}

// SendActualPreview sends each requested message once, with no delivery retries.
func (s *Service) SendActualPreview(ctx context.Context, snapshot opsstats.NotificationSnapshot, changes []string, node string, cpu, memory, disk float64) error {
	daily, ok := FormatDaily(snapshot)
	if !ok {
		return fmt.Errorf("daily projection unavailable")
	}
	catalog := "【真实数据预览】\n🔔 AI Drama · 模型更新\n━━━━━━━━━━━━\n"
	if len(changes) == 0 {
		catalog += "今日统计范围内未发现目录变更"
	} else {
		catalog += fmt.Sprintf("最近变更　%d 项\n\n", len(changes))
		for i, line := range changes {
			if i >= 10 {
				catalog += fmt.Sprintf("其余 %d 项请查看运营后台", len(changes)-i)
				break
			}
			catalog += cleanName(line) + "\n"
		}
	}
	local := time.Now().In(businessZone)
	system := fmt.Sprintf("【真实数据预览】\n🖥 AI Drama · 系统状态\n━━━━━━━━━━━━\n节点　%s\nCPU 使用率　%.1f%%\n内存使用率　%.1f%%\n磁盘使用率　%.1f%%\n\n采样时间　%s\n本次为即时采样，未判定持续告警", cleanName(node), cpu, memory, disk, local.Format("15:04"))
	texts := []string{"【真实数据预览】\n" + daily, catalog, system}
	for i, text := range texts {
		if !s.sendAttempts(ctx, map[string]any{"msgtype": "text", "text": map[string]string{"content": text}}, 1) {
			return fmt.Errorf("preview message %d failed or outcome unknown; not retried", i+1)
		}
		if i == 0 {
			if png := TrendPNG(snapshot.Days); len(png) > 0 && !s.sendPreviewImage(ctx, png) {
				return fmt.Errorf("preview chart failed or outcome unknown; not retried")
			}
		}
	}
	return nil
}
