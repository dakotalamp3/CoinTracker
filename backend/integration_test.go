package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIntegrationMySQL выполняет сквозное интеграционное тестирование с реальной СУБД MySQL.
// Запускается при заданной переменной окружения TEST_MYSQL_DSN.
func TestIntegrationMySQL(t *testing.T) {
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN не задан; пропуск интеграционного теста MySQL")
	}

	realDB, err := sql.Open("mysql", dsn)
	require.NoError(t, err)
	defer realDB.Close()
	require.NoError(t, realDB.Ping())

	// Временно переключаем глобальную переменную db на реальную MySQL
	origDB := db
	db = realDB
	defer func() { db = origDB }()

	// Пересоздаём чистые таблицы для воспроизводимого прогона
	_, _ = realDB.Exec("DROP TABLE IF EXISTS price_alerts")
	_, _ = realDB.Exec("DROP TABLE IF EXISTS coin_prices")
	_, _ = realDB.Exec("DROP TABLE IF EXISTS users")
	require.NoError(t, initSchema(realDB))

	// 1. Регистрация пользователя
	regBody, _ := json.Marshal(User{
		Login:    "int_user",
		Email:    "int_user@mirea.ru",
		Password: "Password123",
	})
	req := httptest.NewRequest("POST", "/SignUp", bytes.NewBuffer(regBody))
	w := httptest.NewRecorder()
	registerHandler(w, req)
	require.Equal(t, http.StatusCreated, w.Result().StatusCode)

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
	require.NotEmpty(t, signUpToken)

	// 2. Подтверждение регистрации по токену
	tokBody, _ := json.Marshal(map[string]string{"token": signUpToken})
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

	// Подменяем userLogin в сессии на реальный логин (как при входе по логину) или проверяем сессию
	cookies := w.Result().Cookies()
	require.NotEmpty(t, cookies)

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

	// 6. Привязка Telegram ID и проверка порогового ценового алерта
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

	var sentChatID int64
	var sentText string
	origNotifier := alertNotifier
	alertNotifier = func(chatID int64, text string) error {
		sentChatID = chatID
		sentText = text
		return nil
	}
	defer func() { alertNotifier = origNotifier }()

	triggered := checkPriceAlerts([]Symbol{{Symbol: "BTCUSDT", Price: 96500.0}})
	assert.Equal(t, 1, triggered)
	assert.Equal(t, int64(987654321), sentChatID)
	assert.Contains(t, sentText, "BTCUSDT")
	assert.Contains(t, sentText, "96500.00")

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
