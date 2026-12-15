package main

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startTestSMTPServer запускает локальный RFC 5321 SMTP-сервер для фактической проверки доставки писем.
func startTestSMTPServer(t *testing.T) (port string, emails <-chan string, cleanup func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ch := make(chan string, 4)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				w := bufio.NewWriter(c)
				writeLine := func(s string) {
					_, _ = w.WriteString(s + "\r\n")
					_ = w.Flush()
				}
				writeLine("220 cointracker.local ESMTP")
				inData := false
				var body strings.Builder
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					line = strings.TrimRight(line, "\r\n")
					if inData {
						if line == "." {
							inData = false
							ch <- body.String()
							writeLine("250 2.0.0 OK")
							continue
						}
						body.WriteString(line + "\n")
						continue
					}
					upper := strings.ToUpper(line)
					switch {
					case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
						writeLine("250-cointracker.local")
						writeLine("250 OK")
					case strings.HasPrefix(upper, "MAIL FROM:"), strings.HasPrefix(upper, "RCPT TO:"):
						writeLine("250 OK")
					case upper == "DATA":
						inData = true
						writeLine("354 End data with <CR><LF>.<CR><LF>")
					case upper == "QUIT":
						writeLine("221 Bye")
						return
					default:
						writeLine("250 OK")
					}
				}
			}(conn)
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	return fmt.Sprintf("%d", addr.Port), ch, func() { _ = ln.Close() }
}

// TestIntegrationMySQL выполняет сквозное интеграционное тестирование с реальной СУБД MySQL,
// реальной отправкой SMTP-письма и фактической отправкой Telegram-сообщения через Bot API.
func TestIntegrationMySQL(t *testing.T) {
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN не задан; пропуск интеграционного теста MySQL")
	}

	realDB, err := sql.Open("mysql", dsn)
	require.NoError(t, err)
	defer realDB.Close()
	require.NoError(t, realDB.Ping())

	origDB := db
	db = realDB
	defer func() { db = origDB }()

	_, _ = realDB.Exec("DROP TABLE IF EXISTS price_alerts")
	_, _ = realDB.Exec("DROP TABLE IF EXISTS coin_prices")
	_, _ = realDB.Exec("DROP TABLE IF EXISTS users")
	require.NoError(t, initSchema(realDB))

	// Локальный SMTP-сервер для фактической проверки отправки письма подтверждения
	smtpPort, receivedEmails, stopSMTP := startTestSMTPServer(t)
	defer stopSMTP()

	origHost, origPort, origUser, origPass := os.Getenv("SMTP_HOST"), os.Getenv("SMTP_PORT"), os.Getenv("SMTP_USER"), os.Getenv("SMTP_PASSWORD")
	_ = os.Setenv("SMTP_HOST", "127.0.0.1")
	_ = os.Setenv("SMTP_PORT", smtpPort)
	_ = os.Setenv("SMTP_USER", "noreply@cointracker.local")
	_ = os.Setenv("SMTP_PASSWORD", "")
	defer func() {
		_ = os.Setenv("SMTP_HOST", origHost)
		_ = os.Setenv("SMTP_PORT", origPort)
		_ = os.Setenv("SMTP_USER", origUser)
		_ = os.Setenv("SMTP_PASSWORD", origPass)
	}()

	// Локальный Telegram Bot API сервер для фактического вызова sendMessageTelegram (без подмены alertNotifier)
	type tgPayload struct {
		ChatID string
		Text   string
	}
	tgMessages := make(chan tgPayload, 4)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"CoinTrackerBot","username":"cointracker_test_bot"}}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			_ = r.ParseForm()
			tgMessages <- tgPayload{
				ChatID: r.FormValue("chat_id"),
				Text:   r.FormValue("text"),
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1,"chat":{"id":987654321,"type":"private"},"text":"ok"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer tgSrv.Close()

	origBot := bot
	testBot, err := tgbotapi.NewBotAPIWithAPIEndpoint("123456:TEST_TOKEN", tgSrv.URL+"/bot%s/%s")
	require.NoError(t, err)
	bot = testBot
	defer func() { bot = origBot }()

	// 1. Регистрация пользователя и фактическая доставка SMTP-письма с 64-символьным токеном
	regBody, _ := json.Marshal(User{
		Login:    "int_user",
		Email:    "int_user@mirea.ru",
		Password: "Password123",
	})
	req := httptest.NewRequest("POST", "/SignUp", bytes.NewBuffer(regBody))
	w := httptest.NewRecorder()
	registerHandler(w, req)
	require.Equal(t, http.StatusCreated, w.Result().StatusCode)

	var emailContent string
	select {
	case emailContent = <-receivedEmails:
	case <-time.After(3 * time.Second):
		t.Fatal("Письмо подтверждения регистрации не доставлено по SMTP")
	}
	assert.Contains(t, emailContent, "To: int_user@mirea.ru")
	reTok := regexp.MustCompile(`token=([0-9a-f]{64})`)
	matches := reTok.FindStringSubmatch(emailContent)
	require.Len(t, matches, 2, "В письме должен присутствовать 64-символьный криптографический токен")
	emailToken := matches[1]

	// Проверяем в реальной MySQL, что данные зашифрованы, а поиск идёт по HMAC-индексу
	var storedLogin, storedEmail, signUpToken string
	err = realDB.QueryRow(
		"SELECT login, email, sign_up_token FROM users WHERE login_hash = ?",
		BlindIndex("int_user", shift),
	).Scan(&storedLogin, &storedEmail, &signUpToken)
	require.NoError(t, err)
	assert.NotEqual(t, "int_user", storedLogin)
	assert.Equal(t, "int_user", caesarDecrypt(storedLogin, shift))
	assert.Equal(t, "int_user@mirea.ru", caesarDecrypt(storedEmail, shift))
	assert.Equal(t, emailToken, signUpToken)

	// 2. Подтверждение регистрации по токену, полученному из SMTP-письма
	tokBody, _ := json.Marshal(map[string]string{"token": emailToken})
	req = httptest.NewRequest("POST", "/api/checkToken", bytes.NewBuffer(tokBody))
	w = httptest.NewRecorder()
	handleCheckToken(w, req)
	require.Equal(t, http.StatusOK, w.Result().StatusCode)
	var tokResp map[string]bool
	require.NoError(t, json.NewDecoder(w.Body).Decode(&tokResp))
	assert.True(t, tokResp["success"])

	// 3. Вход по электронной почте (проверка исправления бага email-авторизации)
	loginBody, _ := json.Marshal(User{
		Login:    "int_user@mirea.ru",
		Password: "Password123",
	})
	req = httptest.NewRequest("POST", "/LogIn", bytes.NewBuffer(loginBody))
	w = httptest.NewRecorder()
	logInHandler(w, req)
	require.Equal(t, http.StatusOK, w.Result().StatusCode)
	require.NotEmpty(t, w.Result().Cookies())

	// Вход по логину для проверки всех защищённых маршрутов
	loginBody2, _ := json.Marshal(User{
		Login:    "int_user",
		Password: "Password123",
	})
	req = httptest.NewRequest("POST", "/LogIn", bytes.NewBuffer(loginBody2))
	w = httptest.NewRecorder()
	logInHandler(w, req)
	require.Equal(t, http.StatusOK, w.Result().StatusCode)
	sessionCookie := w.Result().Cookies()[0]

	// 4. Проверка /api/authenticate с реальной MySQL
	req = httptest.NewRequest("GET", "/api/authenticate", nil)
	req.AddCookie(sessionCookie)
	w = httptest.NewRecorder()
	handleAuthentication(w, req)
	require.Equal(t, http.StatusOK, w.Result().StatusCode)
	var authResp map[string]interface{}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&authResp))
	assert.Equal(t, true, authResp["success"])
	assert.Equal(t, "int_user@mirea.ru", authResp["email"])

	// 5. Сохранение монеты BTCUSDT + проверка защиты от дубликата
	for i := 0; i < 2; i++ {
		coinBody, _ := json.Marshal(map[string]string{"symbol": "BTCUSDT"})
		req = httptest.NewRequest("POST", "/api/saveCoin", bytes.NewBuffer(coinBody))
		req.AddCookie(sessionCookie)
		w = httptest.NewRecorder()
		saveCoinHandler(w, req)
		require.Equal(t, http.StatusOK, w.Result().StatusCode)
	}
	var coinsRaw []byte
	err = realDB.QueryRow("SELECT coins_list FROM users WHERE login_hash = ?", BlindIndex("int_user", shift)).Scan(&coinsRaw)
	require.NoError(t, err)
	var coins []string
	require.NoError(t, json.Unmarshal(coinsRaw, &coins))
	assert.Equal(t, []string{"BTCUSDT"}, coins)

	// 6. Привязка Telegram ID и фактическая отправка порогового алерта через sendMessageTelegram -> Bot API
	_, err = realDB.Exec(
		"UPDATE users SET telegram_id = ?, telegram_id_hash = ? WHERE login_hash = ?",
		Encrypt("987654321", shift), BlindIndex("987654321", shift), BlindIndex("int_user", shift),
	)
	require.NoError(t, err)

	alertBody, _ := json.Marshal(map[string]interface{}{
		"symbol":       "BTCUSDT",
		"target_price": 95000.0,
		"direction":    "above",
	})
	req = httptest.NewRequest("POST", "/api/alerts", bytes.NewBuffer(alertBody))
	req.AddCookie(sessionCookie)
	w = httptest.NewRecorder()
	alertsHandler(w, req)
	require.Equal(t, http.StatusCreated, w.Result().StatusCode)

	triggered := checkPriceAlerts([]Symbol{{Symbol: "BTCUSDT", Price: 96500.0}})
	assert.Equal(t, 1, triggered)

	var sentTG tgPayload
	select {
	case sentTG = <-tgMessages:
	case <-time.After(3 * time.Second):
		t.Fatal("Telegram-уведомление не отправлено через Bot API")
	}
	assert.Equal(t, "987654321", sentTG.ChatID)
	assert.Contains(t, sentTG.Text, "BTCUSDT")
	assert.Contains(t, sentTG.Text, "96500.00")

	// Повторный вызов не должен отправлять дубликат алерта
	assert.Equal(t, 0, checkPriceAlerts([]Symbol{{Symbol: "BTCUSDT", Price: 97000.0}}))

	// 7. Удаление монеты BTCUSDT
	rmBody, _ := json.Marshal(map[string]string{"symbol": "BTCUSDT"})
	req = httptest.NewRequest("POST", "/api/removeCoin", bytes.NewBuffer(rmBody))
	req.AddCookie(sessionCookie)
	w = httptest.NewRecorder()
	removeCoinHandler(w, req)
	require.Equal(t, http.StatusOK, w.Result().StatusCode)

	err = realDB.QueryRow("SELECT coins_list FROM users WHERE login_hash = ?", BlindIndex("int_user", shift)).Scan(&coinsRaw)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(coinsRaw, &coins))
	assert.Empty(t, coins)

	// 8. Блокировка пользователя и отказ по ранее выданной cookie
	_, err = realDB.Exec("UPDATE users SET is_banned = TRUE WHERE login_hash = ?", BlindIndex("int_user", shift))
	require.NoError(t, err)

	req = httptest.NewRequest("GET", "/api/authenticate", nil)
	req.AddCookie(sessionCookie)
	w = httptest.NewRecorder()
	handleAuthentication(w, req)
	assert.Equal(t, http.StatusForbidden, w.Result().StatusCode)
}

// TestRealTelegramAlert отправляет реальное пороговое уведомление в живой Telegram-бот
// при заданных переменных окружения TEST_REAL_TELEGRAM_TOKEN и TEST_REAL_TELEGRAM_CHAT_ID.
func TestRealTelegramAlert(t *testing.T) {
	token := os.Getenv("TEST_REAL_TELEGRAM_TOKEN")
	chatIDStr := os.Getenv("TEST_REAL_TELEGRAM_CHAT_ID")
	if token == "" || chatIDStr == "" {
		t.Skip("TEST_REAL_TELEGRAM_TOKEN / TEST_REAL_TELEGRAM_CHAT_ID не заданы; пропуск живой отправки в Telegram")
	}
	realBot, err := tgbotapi.NewBotAPI(token)
	require.NoError(t, err)
	origBot := bot
	bot = realBot
	defer func() { bot = origBot }()

	var chatID int64
	_, err = fmt.Sscanf(chatIDStr, "%d", &chatID)
	require.NoError(t, err)

	err = sendMessageTelegram(chatID, "Алерт цены BTCUSDT: текущая цена 96500.00 (условие >= 95000.00) [Проверка CoinTracker]")
	require.NoError(t, err)
}
