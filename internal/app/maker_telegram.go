package app

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/notify"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

var (
	makerBotToken        = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)
	makerChat            = regexp.MustCompile(`^-?[1-9][0-9]{0,18}$`)
	ErrMakerSettings     = errors.New("请检查机器人 Token 或数字群组 ID")
	ErrMakerAlertChannel = errors.New("请先在爆仓预警中保存并启用机器人和数字群组 ID")
	ErrMakerTokenMissing = errors.New("请先保存机器人 Token")
	ErrMakerBotTest      = errors.New("无法验证机器人，请检查 Token 和网络连接")
	ErrMakerChatTest     = errors.New("测试消息发送失败，请检查已保存的 Token、群组 ID 和机器人发言权限")
	ErrMakerPartialTest  = errors.New("BTC 测试消息已发送，ETH 发送未确认，请先查看群组，避免重复发送")
)

// Keep the local encryption key separate from the database and bind the
// ciphertext to its owner. Never return the stored token to the browser.
func (s *Service) makerCipher(create bool) (cipher.AEAD, error) {
	if s.cfg.DatabasePath == "" {
		return nil, errors.New("missing database path")
	}
	path := filepath.Join(filepath.Dir(s.cfg.DatabasePath), ".maker-telegram.key")
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && create {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		file, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if openErr != nil {
			return nil, openErr
		}
		_, err = file.Write(key)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("invalid local notification key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (s *Service) MakerTelegram(ctx context.Context, user string) (store.MakerSubscription, error) {
	return s.store.MakerSubscription(ctx, user)
}

// Use only this tenant's explicitly saved destination. Never let a browser
// redirect a stored bot to a supplied chat, or inherit environment credentials.
func (s *Service) UseAlertTelegramForMaker(ctx context.Context, user string) error {
	if strings.TrimSpace(user) == "" {
		return ErrMakerSettings
	}
	v, found, err := s.store.AlertSettingsForTenant(ctx, user)
	if err != nil {
		return err
	}
	if !found || !v.TelegramEnabled || v.TelegramToken == "" || !makerChat.MatchString(v.TelegramChatID) {
		return ErrMakerAlertChannel
	}
	return s.SaveMakerTelegram(ctx, user, v.TelegramToken, v.TelegramChatID)
}

func (s *Service) SaveMakerTelegram(ctx context.Context, user, token, chat string) error {
	token, chat = strings.TrimSpace(token), strings.TrimSpace(chat)
	if user == "" || (token == "" && chat == "") || (chat != "" && !makerChat.MatchString(chat)) ||
		len(token) > 256 || (token != "" && !makerBotToken.MatchString(token)) {
		return ErrMakerSettings
	}
	// Serialize partial updates so saving one field never overwrites the other.
	s.makerSettingsMu.Lock()
	defer s.makerSettingsMu.Unlock()
	v, err := s.store.MakerSubscription(ctx, user)
	if err != nil {
		return err
	}
	if token != "" {
		box, err := s.makerCipher(true)
		if err != nil {
			return err
		}
		v.Sealed = box.Seal(nil, nil, []byte(token), []byte(user))
	} else if len(v.Sealed) > 0 {
		if _, err := s.makerToken(v); err != nil {
			return err
		}
	} else {
		v.Sealed = []byte{} // The existing sealed_token column is NOT NULL.
	}
	if chat != "" {
		v.ChatID = chat
	}
	v.EnabledAt = 0
	if len(v.Sealed) > 0 && v.ChatID != "" {
		v.EnabledAt = time.Now().UnixMilli()
	}
	return s.store.SaveMakerSubscription(ctx, v)
}

func (s *Service) DeleteMakerTelegram(ctx context.Context, user string) error {
	s.makerSettingsMu.Lock()
	defer s.makerSettingsMu.Unlock()
	return s.store.DeleteMakerSubscription(ctx, user)
}

func (s *Service) makerToken(v store.MakerSubscription) (string, error) {
	if len(v.Sealed) == 0 {
		return "", ErrMakerTokenMissing
	}
	box, err := s.makerCipher(false)
	if err != nil {
		return "", err
	}
	plain, err := box.Open(nil, nil, v.Sealed, []byte(v.User))
	return string(plain), err
}

// Test one field without changing the subscription or its delivery cursor.
func (s *Service) TestMakerTelegram(ctx context.Context, user, field, token, chat string) error {
	token, chat = strings.TrimSpace(token), strings.TrimSpace(chat)
	switch field {
	case "token":
		if chat != "" || len(token) > 256 || (token != "" && !makerBotToken.MatchString(token)) {
			return ErrMakerSettings
		}
	case "chat":
		if token != "" || !makerChat.MatchString(chat) {
			return ErrMakerSettings
		}
	default:
		return ErrMakerSettings
	}
	if token == "" {
		v, err := s.store.MakerSubscription(ctx, user)
		if err != nil {
			return err
		}
		token, err = s.makerToken(v)
		if err != nil {
			return err
		}
	}
	bot := notify.NewTelegram(s.cfg.TelegramAPIBase)
	// Telegram errors can contain the bot URL. Only expose fixed error messages.
	if field == "token" {
		if bot.CheckToken(ctx, token) != nil {
			return ErrMakerBotTest
		}
		return nil
	}
	// Use one cutoff for both messages. Each sendPhoto owns its caption,
	// including when the other symbol must fall back to plain text.
	now := time.Now()
	for i, sym := range s.gammaSymbols() {
		message, photo := s.MakerTelegramPreview(ctx, now, sym, true)
		if sendMakerNotification(ctx, bot, token, chat, sym, message, photo) == "failed" {
			if i > 0 {
				return ErrMakerPartialTest
			}
			return ErrMakerChatTest
		}
	}
	return nil
}

func makerCrossMessage(symbol string, c MakerCross) string {
	direction := "↑ 上穿"
	if c.Direction < 0 {
		direction = "↓ 下穿"
	}
	effect := "暂无法判断"
	if c.Effect > 0 {
		effect = "磁吸效应"
	} else if c.Effect < 0 {
		effect = "波动放大"
	}
	at := time.UnixMilli(c.At).In(alertChartLocation)
	return fmt.Sprintf("%s %s Gamma Flip\n确认时间　%s（北京时间）\nFlip 价　%.2f USDT\n1 分钟收盘价　%.2f USDT\n预计效应　%s", symbol, direction, at.Format("2006-01-02 15:04"), c.Flip, c.Price, effect)
}

func makerCrossCaption(symbol string, event MakerCross, end time.Time, events []MakerCross) string {
	from, to := end.Add(-24*time.Hour).UnixMilli(), end.UnixMilli()
	up, down := 0, 0
	for _, e := range events {
		if e.At <= from || e.At > to {
			continue
		}
		if e.Direction > 0 {
			up++
		} else {
			down++
		}
	}
	return makerCrossMessage(symbol, event) + fmt.Sprintf("\n近 24 小时（永续合约 1 分钟确认）　上穿 %d 次 · 下穿 %d 次", up, down)
}

// MakerTelegramPreview uses the same payload as the group test, without claiming
// events or reading any subscription. An empty symbol keeps legacy preview
// links working. Delivery always requests a single symbol.
func (s *Service) MakerTelegramPreview(ctx context.Context, now time.Time, symbol string, withCharts bool) (string, []byte) {
	end := now.UTC().Add(-5 * time.Second).Truncate(time.Minute)
	var parts []string
	var charts []image.Image
	for _, sym := range s.gammaSymbols() {
		if symbol != "" && symbol != sym {
			continue
		}
		h, err := s.makerPageCrossings(ctx, sym, end)
		var caption string
		switch {
		case err != nil || h.Compared == 0:
			caption = sym + " · 暂无有效的穿越数据"
		case len(h.Events) == 0:
			caption = sym + " · 近 7 天未确认穿越"
		default:
			caption = makerCrossCaption(sym, h.Events[len(h.Events)-1], end, h.Events)
		}
		parts = append(parts, "【测试】"+caption)
		if withCharts && err == nil {
			if trend, err := s.makerTrend(ctx, sym, end, h.Events); err == nil {
				charts = append(charts, trend)
			}
		}
	}
	var photo []byte
	if len(charts) > 0 {
		photo, _ = stackMakerCharts(charts...)
	}
	return strings.Join(parts, "\n\n"), photo
}

func (s *Service) makerTelegramLoop(ctx context.Context) {
	sender := notify.NewTelegram(s.cfg.TelegramAPIBase)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := s.sendMakerCrosses(ctx, now.UTC(), sender); err != nil && ctx.Err() == nil {
				// Transport errors may contain credential-bearing URLs.
				s.log.Warn("maker flip notification cycle failed")
			}
		}
	}
}

type makerSender interface {
	notify.Sender
	notify.PhotoSender
}

func sendMakerNotification(ctx context.Context, sender makerSender, token, chat, symbol, caption string, photo []byte) string {
	if len(photo) > 0 && sender.SendPhoto(ctx, token, chat, photo, symbol+"-24h.png", caption) == nil {
		return "sent"
	}
	if sender.Send(ctx, token, chat, caption+"\n\n24 小时趋势图暂不可用。") == nil {
		return "text_only"
	}
	return "failed"
}

// MakerCrossPreview reproduces the latest live notification without sending it.
func (s *Service) MakerCrossPreview(ctx context.Context, symbol string) (string, []byte, error) {
	h, err := s.makerPageCrossings(ctx, symbol, time.Now().UTC().Truncate(time.Minute))
	if err != nil {
		return "", nil, err
	}
	if len(h.Events) == 0 {
		return "", nil, errors.New("no recent Gamma Flip crossing")
	}
	return s.makerCrossNotification(ctx, symbol, h.Events[len(h.Events)-1])
}

// A late poll can find several crossings. Anchor each chart and its counts
// to the claimed event so a subsequent crossing never appears in this alert.
func (s *Service) makerCrossNotification(ctx context.Context, symbol string, event MakerCross) (string, []byte, error) {
	end := time.UnixMilli(event.At).UTC()
	h, err := s.makerCrossHistory(ctx, symbol, end.Add(-24*time.Hour), end.Add(-time.Minute))
	if err != nil {
		return makerCrossMessage(symbol, event), nil, err
	}
	events := append(h.Events, event)
	caption := makerCrossCaption(symbol, event, end, events)
	trend, err := s.makerTrend(ctx, symbol, end, events)
	if err != nil {
		return caption, nil, err
	}
	photo, err := chartPNG(trend)
	return caption, photo, err
}

func (s *Service) sendMakerCrosses(ctx context.Context, now time.Time, sender makerSender) error {
	users, err := s.store.MakerSubscribers(ctx, s.cfg.AuthUsername)
	if err != nil || len(users) == 0 {
		return err
	}
	// Allow the minute collector to finish. Revisit late arrivals for five minutes.
	end := now.Add(-5 * time.Second).Truncate(time.Minute)
	for _, sym := range s.gammaSymbols() {
		h, err := s.makerCrossHistory(ctx, sym, end.Add(-5*time.Minute), end)
		if err != nil {
			return err
		}
		for _, event := range h.Events {
			var photo []byte
			var message string
			for _, user := range users {
				v, err := s.store.MakerSubscription(ctx, user)
				if err != nil {
					return err
				}
				if v.EnabledAt == 0 || event.At <= v.EnabledAt {
					continue
				}
				claimed, err := s.store.ClaimMakerCross(ctx, v, sym, event.At)
				if err != nil {
					return err
				}
				if !claimed {
					continue
				}
				status := "failed"
				if token, err := s.makerToken(v); err == nil {
					if message == "" {
						message, photo, _ = s.makerCrossNotification(ctx, sym, event)
					}
					status = sendMakerNotification(ctx, sender, token, v.ChatID, sym, message, photo)
				}
				if err := s.store.MakerDelivery(ctx, v, status); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
