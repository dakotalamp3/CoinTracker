package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gorilla/sessions"
	"github.com/stretchr/testify/assert"
	"golang.org/x/crypto/bcrypt"
)

var mock sqlmock.Sqlmock

func TestMain(m *testing.M) {
	var err error
	var testDB *sql.DB
	testDB, mock, err = sqlmock.New()
	if err != nil {
		panic(err)
	}
	db = testDB
	store = sessions.NewCookieStore([]byte("test-session-secret-key-32-bytes"))
	shift = "test-aes-256-gcm-encryption-key"

	code := m.Run()
	testDB.Close()
	os.Exit(code)
}

func makeSessionCookie(t *testing.T, login string) *http.Cookie {
	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	session, err := store.Get(req, "session-name")
	assert.NoError(t, err)
	session.Values["authenticated"] = true
	session.Values["userLogin"] = login
	err = session.Save(req, w)
	assert.NoError(t, err)
	cookies := w.Result().Cookies()
	assert.NotEmpty(t, cookies)
	return cookies[0]
}

func TestIsPasswordStrong(t *testing.T) {
	tests := []struct {
		name     string
		password string
		want     bool
	}{
		{"Strong password", "Password123", true},
		{"Too short", "Pass1", false},
		{"No uppercase", "password123", false},
		{"No lowercase", "PASSWORD123", false},
		{"No digits", "Password", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isPasswordStrong(tt.password))
		})
	}
}

func TestEncryptDecryptAES(t *testing.T) {
	tests := []struct {
		name string
		data string
	}{
		{"Email", "student@mirea.ru"},
		{"Login", "dolgov_ma"},
		{"Telegram ID", "123456789"},
		{"Empty string", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			enc1 := Encrypt(tt.data, shift)
			enc2 := Encrypt(tt.data, shift)
			assert.NotEqual(t, enc1, enc2, "Random nonce must produce different ciphertexts for identical plaintext")
			if tt.data != "" {
				assert.NotEqual(t, tt.data, enc1)
			}
			assert.Equal(t, tt.data, caesarDecrypt(enc1, shift))
			assert.Equal(t, tt.data, caesarDecrypt(enc2, shift))

			idx1 := BlindIndex(tt.data, shift)
			idx2 := BlindIndex(tt.data, shift)
			assert.Equal(t, idx1, idx2, "HMAC-SHA256 blind index must be deterministic for SQL lookup")
			assert.Len(t, idx1, 64)
		})
	}
}

func TestRegisterHandler(t *testing.T) {
	t.Run("Successful registration", func(t *testing.T) {
		mock.ExpectQuery("SELECT login, email, sign_up_token FROM users WHERE email_hash =").
			WithArgs(BlindIndex("new@example.com", shift)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery("SELECT login, email, sign_up_token FROM users WHERE login_hash =").
			WithArgs(BlindIndex("newuser", shift)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectExec("INSERT INTO users").
			WillReturnResult(sqlmock.NewResult(1, 1))

		body, _ := json.Marshal(User{Login: "newuser", Email: "new@example.com", Password: "Password123"})
		req := httptest.NewRequest("POST", "/SignUp", bytes.NewBuffer(body))
		w := httptest.NewRecorder()
		registerHandler(w, req)

		assert.Equal(t, http.StatusCreated, w.Result().StatusCode)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Weak password", func(t *testing.T) {
		body, _ := json.Marshal(User{Login: "newuser", Email: "new@example.com", Password: "weak"})
		req := httptest.NewRequest("POST", "/SignUp", bytes.NewBuffer(body))
		w := httptest.NewRecorder()
		registerHandler(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Result().StatusCode)
		assert.Contains(t, w.Body.String(), "PasswordIsTooWeak")
	})

	t.Run("Email already exists", func(t *testing.T) {
		mock.ExpectQuery("SELECT login, email, sign_up_token FROM users WHERE email_hash =").
			WithArgs(BlindIndex("dup@example.com", shift)).
			WillReturnRows(sqlmock.NewRows([]string{"login", "email", "sign_up_token"}).
				AddRow("encLogin", "encEmail", nil))

		body, _ := json.Marshal(User{Login: "dupuser", Email: "dup@example.com", Password: "Password123"})
		req := httptest.NewRequest("POST", "/SignUp", bytes.NewBuffer(body))
		w := httptest.NewRecorder()
		registerHandler(w, req)

		assert.Equal(t, http.StatusConflict, w.Result().StatusCode)
		assert.Contains(t, w.Body.String(), "UserAlreadyExistsWithEmailAndNoToken")
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestLogInHandler(t *testing.T) {
	hashedPassword, _ := bcrypt.GenerateFromPassword([]byte("Password123"), bcrypt.DefaultCost)

	t.Run("Successful login with email", func(t *testing.T) {
		rows := sqlmock.NewRows([]string{"login", "email", "password", "is_banned", "is_admin", "sign_up_token", "sign_up_token_del_time", "recovery_token", "recovery_token_del_time"}).
			AddRow(Encrypt("testuser", shift), Encrypt("test@example.com", shift), string(hashedPassword), false, false, nil, nil, nil, nil)
		mock.ExpectQuery("SELECT login, email, password, is_banned, is_admin, sign_up_token, sign_up_token_del_time, recovery_token, recovery_token_del_time FROM users WHERE email_hash =").
			WithArgs(BlindIndex("test@example.com", shift)).
			WillReturnRows(rows)

		body, _ := json.Marshal(User{Login: "test@example.com", Password: "Password123"})
		req := httptest.NewRequest("POST", "/LogIn", bytes.NewBuffer(body))
		w := httptest.NewRecorder()
		logInHandler(w, req)

		assert.Equal(t, http.StatusOK, w.Result().StatusCode)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Successful login with username", func(t *testing.T) {
		rows := sqlmock.NewRows([]string{"login", "email", "password", "is_banned", "is_admin", "sign_up_token", "sign_up_token_del_time", "recovery_token", "recovery_token_del_time"}).
			AddRow(Encrypt("testuser", shift), Encrypt("test@example.com", shift), string(hashedPassword), false, false, nil, nil, nil, nil)
		mock.ExpectQuery("SELECT login, email, password, is_banned, is_admin, sign_up_token, sign_up_token_del_time, recovery_token, recovery_token_del_time FROM users WHERE login_hash =").
			WithArgs(BlindIndex("testuser", shift)).
			WillReturnRows(rows)

		body, _ := json.Marshal(User{Login: "testuser", Password: "Password123"})
		req := httptest.NewRequest("POST", "/LogIn", bytes.NewBuffer(body))
		w := httptest.NewRecorder()
		logInHandler(w, req)

		assert.Equal(t, http.StatusOK, w.Result().StatusCode)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Banned user cannot log in", func(t *testing.T) {
		rows := sqlmock.NewRows([]string{"login", "email", "password", "is_banned", "is_admin", "sign_up_token", "sign_up_token_del_time", "recovery_token", "recovery_token_del_time"}).
			AddRow(Encrypt("banneduser", shift), Encrypt("ban@example.com", shift), string(hashedPassword), true, false, nil, nil, nil, nil)
		mock.ExpectQuery("SELECT login, email, password, is_banned, is_admin, sign_up_token, sign_up_token_del_time, recovery_token, recovery_token_del_time FROM users WHERE login_hash =").
			WithArgs(BlindIndex("banneduser", shift)).
			WillReturnRows(rows)

		body, _ := json.Marshal(User{Login: "banneduser", Password: "Password123"})
		req := httptest.NewRequest("POST", "/LogIn", bytes.NewBuffer(body))
		w := httptest.NewRecorder()
		logInHandler(w, req)

		assert.Equal(t, http.StatusForbidden, w.Result().StatusCode)
		assert.Contains(t, w.Body.String(), "UserIsBanned")
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestBannedUserWithExistingSession(t *testing.T) {
	cookie := makeSessionCookie(t, "active_user")

	t.Run("handleAuthentication rejects existing cookie if user is banned", func(t *testing.T) {
		rows := sqlmock.NewRows([]string{"coins_list", "email", "is_admin", "telegram_id", "super_admin", "is_banned"}).
			AddRow([]byte(`["BTCUSDT"]`), Encrypt("active@example.com", shift), false, nil, false, true)
		mock.ExpectQuery("SELECT coins_list, email, is_admin, telegram_id, super_admin, is_banned FROM users WHERE login_hash =").
			WithArgs(BlindIndex("active_user", shift)).
			WillReturnRows(rows)

		req := httptest.NewRequest("GET", "/api/authenticate", nil)
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		handleAuthentication(w, req)

		assert.Equal(t, http.StatusForbidden, w.Result().StatusCode)
		var resp map[string]interface{}
		json.NewDecoder(w.Body).Decode(&resp)
		assert.Equal(t, false, resp["success"])
		assert.Equal(t, "UserIsBanned", resp["error"])
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("saveCoinHandler rejects existing cookie if user is banned", func(t *testing.T) {
		rows := sqlmock.NewRows([]string{"coins_list", "is_banned"}).
			AddRow([]byte(`["BTCUSDT"]`), true)
		mock.ExpectQuery("SELECT coins_list, is_banned FROM users WHERE login_hash =").
			WithArgs(BlindIndex("active_user", shift)).
			WillReturnRows(rows)

		body, _ := json.Marshal(map[string]string{"symbol": "ETHUSDT"})
		req := httptest.NewRequest("POST", "/api/saveCoin", bytes.NewBuffer(body))
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		saveCoinHandler(w, req)

		assert.Equal(t, http.StatusForbidden, w.Result().StatusCode)
		assert.Contains(t, w.Body.String(), "UserIsBanned")
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestExpiredTokens(t *testing.T) {
	t.Run("Expired sign_up_token returns success=false", func(t *testing.T) {
		expiredTime := time.Now().Add(-2 * time.Hour)
		rows := sqlmock.NewRows([]string{"login_hash", "email", "sign_up_token_del_time"}).
			AddRow(BlindIndex("testuser", shift), Encrypt("test@example.com", shift), expiredTime)
		mock.ExpectQuery("SELECT login_hash, email, sign_up_token_del_time FROM users WHERE sign_up_token =").
			WithArgs("expired-signup-token").
			WillReturnRows(rows)

		body, _ := json.Marshal(map[string]string{"token": "expired-signup-token"})
		req := httptest.NewRequest("POST", "/api/checkToken", bytes.NewBuffer(body))
		w := httptest.NewRecorder()
		handleCheckToken(w, req)

		assert.Equal(t, http.StatusOK, w.Result().StatusCode)
		var resp map[string]bool
		json.NewDecoder(w.Body).Decode(&resp)
		assert.False(t, resp["success"])
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Expired recovery_token returns success=false", func(t *testing.T) {
		mock.ExpectQuery("SELECT login FROM users WHERE recovery_token = \\? AND recovery_token_del_time > NOW\\(\\)").
			WithArgs("expired-rec-token").
			WillReturnError(sql.ErrNoRows)

		body, _ := json.Marshal(map[string]string{"recovery_token": "expired-rec-token"})
		req := httptest.NewRequest("POST", "/api/confirmRecoveryToken", bytes.NewBuffer(body))
		w := httptest.NewRecorder()
		confirmRecoveryTokenHandler(w, req)

		assert.Equal(t, http.StatusOK, w.Result().StatusCode)
		var resp map[string]bool
		json.NewDecoder(w.Body).Decode(&resp)
		assert.False(t, resp["success"])
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Expired telegram_id_token returns success=false", func(t *testing.T) {
		mock.ExpectQuery("SELECT login FROM users WHERE telegram_id_token = \\? AND telegram_id_token_del_time > NOW\\(\\)").
			WithArgs("expired-tg-token").
			WillReturnError(sql.ErrNoRows)

		body, _ := json.Marshal(map[string]string{"telegram_id_token": "expired-tg-token"})
		req := httptest.NewRequest("POST", "/api/confirmTelegramIdToken", bytes.NewBuffer(body))
		w := httptest.NewRecorder()
		confirmTelegramIdTokenHandler(w, req)

		assert.Equal(t, http.StatusOK, w.Result().StatusCode)
		var resp map[string]bool
		json.NewDecoder(w.Body).Decode(&resp)
		assert.False(t, resp["success"])
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSaveAndRemoveCoinHandler(t *testing.T) {
	cookie := makeSessionCookie(t, "testuser")

	t.Run("Save new coin BTCUSDT", func(t *testing.T) {
		mock.ExpectQuery("SELECT coins_list, is_banned FROM users WHERE login_hash =").
			WithArgs(BlindIndex("testuser", shift)).
			WillReturnRows(sqlmock.NewRows([]string{"coins_list", "is_banned"}).AddRow([]byte(`[]`), false))
		mock.ExpectExec("UPDATE users SET coins_list = \\? WHERE login_hash = \\?").
			WithArgs(`["BTCUSDT"]`, BlindIndex("testuser", shift)).
			WillReturnResult(sqlmock.NewResult(1, 1))

		body, _ := json.Marshal(map[string]string{"symbol": "BTCUSDT"})
		req := httptest.NewRequest("POST", "/api/saveCoin", bytes.NewBuffer(body))
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		saveCoinHandler(w, req)

		assert.Equal(t, http.StatusOK, w.Result().StatusCode)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Duplicate coin is not added twice", func(t *testing.T) {
		mock.ExpectQuery("SELECT coins_list, is_banned FROM users WHERE login_hash =").
			WithArgs(BlindIndex("testuser", shift)).
			WillReturnRows(sqlmock.NewRows([]string{"coins_list", "is_banned"}).AddRow([]byte(`["BTCUSDT"]`), false))

		body, _ := json.Marshal(map[string]string{"symbol": "BTCUSDT"})
		req := httptest.NewRequest("POST", "/api/saveCoin", bytes.NewBuffer(body))
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		saveCoinHandler(w, req)

		assert.Equal(t, http.StatusOK, w.Result().StatusCode)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Remove coin BTCUSDT", func(t *testing.T) {
		mock.ExpectQuery("SELECT coins_list, is_banned FROM users WHERE login_hash =").
			WithArgs(BlindIndex("testuser", shift)).
			WillReturnRows(sqlmock.NewRows([]string{"coins_list", "is_banned"}).AddRow([]byte(`["BTCUSDT","ETHUSDT"]`), false))
		mock.ExpectExec("UPDATE users SET coins_list = \\? WHERE login_hash = \\?").
			WithArgs(`["ETHUSDT"]`, BlindIndex("testuser", shift)).
			WillReturnResult(sqlmock.NewResult(1, 1))

		body, _ := json.Marshal(map[string]string{"symbol": "BTCUSDT"})
		req := httptest.NewRequest("POST", "/api/removeCoin", bytes.NewBuffer(body))
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		removeCoinHandler(w, req)

		assert.Equal(t, http.StatusOK, w.Result().StatusCode)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestExternalAPITimeoutAndUnavailable(t *testing.T) {
	origBybit := bybitBaseURL
	origGemini := geminiURL
	origClient := httpClient
	defer func() {
		bybitBaseURL = origBybit
		geminiURL = origGemini
		httpClient = origClient
	}()

	t.Run("Bybit API returns HTTP 500 error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`internal error`))
		}))
		defer srv.Close()

		bybitBaseURL = srv.URL
		_, err := FetchAndPrintSymbols("test-key", "spot")
		assert.Error(t, err)
	})

	t.Run("Bybit API timeout is enforced by httpClient", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(150 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		bybitBaseURL = srv.URL
		httpClient = &http.Client{Timeout: 30 * time.Millisecond}
		_, err := FetchAndPrintSymbols("test-key", "spot")
		assert.Error(t, err)
		errLower := strings.ToLower(err.Error())
		assert.True(t, strings.Contains(errLower, "timeout") || strings.Contains(errLower, "deadline"), err.Error())
	})

	t.Run("Gemini API unavailable returns HTTP 500 gracefully", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		geminiURL = srv.URL
		srv.Close() // Force connection refused

		httpClient = &http.Client{Timeout: 2 * time.Second}
		body, _ := json.Marshal(RequestBody{Input: "Что с BTC?", History: []string{}})
		req := httptest.NewRequest("POST", "/api/gemini", bytes.NewBuffer(body))
		w := httptest.NewRecorder()
		geminiHandler(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Result().StatusCode)
		assert.Contains(t, w.Body.String(), "Error contacting Gemini server")
	})
}

func TestBanAndUnBanUserHandler(t *testing.T) {
	adminCookie := makeSessionCookie(t, "admin")

	t.Run("Admin successfully bans regular user", func(t *testing.T) {
		mock.ExpectQuery("SELECT login, email, is_admin, super_admin FROM users WHERE login_hash =").
			WithArgs(BlindIndex("admin", shift)).
			WillReturnRows(sqlmock.NewRows([]string{"login", "email", "is_admin", "super_admin"}).
				AddRow(Encrypt("admin", shift), Encrypt("admin@example.com", shift), true, false))
		mock.ExpectQuery("SELECT login, email, is_banned, is_admin, super_admin, unban_reason FROM users WHERE email_hash =").
			WithArgs(BlindIndex("user@example.com", shift)).
			WillReturnRows(sqlmock.NewRows([]string{"login", "email", "is_banned", "is_admin", "super_admin", "unban_reason"}).
				AddRow(Encrypt("user", shift), Encrypt("user@example.com", shift), false, false, false, nil))
		mock.ExpectExec("UPDATE users SET is_banned = TRUE").
			WillReturnResult(sqlmock.NewResult(1, 1))

		body, _ := json.Marshal(map[string]string{"email": "user@example.com", "reason": "Spam"})
		req := httptest.NewRequest("POST", "/BlockUser", bytes.NewBuffer(body))
		req.AddCookie(adminCookie)
		w := httptest.NewRecorder()
		BanUserHandler(w, req)

		assert.Equal(t, http.StatusOK, w.Result().StatusCode)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestPriceAlertsUnit(t *testing.T) {
	cookie := makeSessionCookie(t, "testuser")

	t.Run("Create threshold alert via POST /api/alerts", func(t *testing.T) {
		mock.ExpectQuery("SELECT is_banned FROM users WHERE login_hash =").
			WithArgs(BlindIndex("testuser", shift)).
			WillReturnRows(sqlmock.NewRows([]string{"is_banned"}).AddRow(false))
		mock.ExpectExec("INSERT INTO price_alerts").
			WithArgs(BlindIndex("testuser", shift), "BTCUSDT", 95000.0, "above").
			WillReturnResult(sqlmock.NewResult(1, 1))

		body, _ := json.Marshal(map[string]interface{}{
			"symbol":       "BTCUSDT",
			"target_price": 95000.0,
			"direction":    "above",
		})
		req := httptest.NewRequest("POST", "/api/alerts", bytes.NewBuffer(body))
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		alertsHandler(w, req)

		assert.Equal(t, http.StatusCreated, w.Result().StatusCode)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Invalid alert parameters rejected with HTTP 400", func(t *testing.T) {
		mock.ExpectQuery("SELECT is_banned FROM users WHERE login_hash =").
			WithArgs(BlindIndex("testuser", shift)).
			WillReturnRows(sqlmock.NewRows([]string{"is_banned"}).AddRow(false))

		body, _ := json.Marshal(map[string]interface{}{
			"symbol":       "BTCUSDT",
			"target_price": -100.0,
			"direction":    "invalid",
		})
		req := httptest.NewRequest("POST", "/api/alerts", bytes.NewBuffer(body))
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		alertsHandler(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Result().StatusCode)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("checkPriceAlerts triggers notification when threshold reached", func(t *testing.T) {
		rows := sqlmock.NewRows([]string{"id", "symbol", "target_price", "direction", "telegram_id"}).
			AddRow(1, "BTCUSDT", 95000.0, "above", Encrypt("123456789", shift))
		mock.ExpectQuery("SELECT a.id, a.symbol, a.target_price, a.direction, u.telegram_id FROM price_alerts").
			WillReturnRows(rows)
		mock.ExpectExec("UPDATE price_alerts SET is_triggered = TRUE WHERE id =").
			WithArgs(1).
			WillReturnResult(sqlmock.NewResult(1, 1))

		var gotChat int64
		var gotMsg string
		orig := alertNotifier
		alertNotifier = func(chatID int64, text string) error {
			gotChat = chatID
			gotMsg = text
			return nil
		}
		defer func() { alertNotifier = orig }()

		count := checkPriceAlerts([]Symbol{{Symbol: "BTCUSDT", Price: 96000.0}})
		assert.Equal(t, 1, count)
		assert.Equal(t, int64(123456789), gotChat)
		assert.Contains(t, gotMsg, "BTCUSDT")
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Alert remains untriggered when Telegram delivery fails", func(t *testing.T) {
		rows := sqlmock.NewRows([]string{"id", "symbol", "target_price", "direction", "telegram_id"}).
			AddRow(2, "BTCUSDT", 95000.0, "above", Encrypt("123456789", shift))
		mock.ExpectQuery("SELECT a.id, a.symbol, a.target_price, a.direction, u.telegram_id FROM price_alerts").
			WillReturnRows(rows)

		orig := alertNotifier
		alertNotifier = func(chatID int64, text string) error {
			return errors.New("telegram network error")
		}
		defer func() { alertNotifier = orig }()

		count := checkPriceAlerts([]Symbol{{Symbol: "BTCUSDT", Price: 96000.0}})
		assert.Equal(t, 0, count)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Concurrent checkPriceAlerts calls do not send duplicate alerts", func(t *testing.T) {
		rows1 := sqlmock.NewRows([]string{"id", "symbol", "target_price", "direction", "telegram_id"}).
			AddRow(3, "ETHUSDT", 3500.0, "above", Encrypt("555666", shift))
		rows2 := sqlmock.NewRows([]string{"id", "symbol", "target_price", "direction", "telegram_id"})

		mock.ExpectQuery("SELECT a.id, a.symbol, a.target_price, a.direction, u.telegram_id FROM price_alerts").
			WillReturnRows(rows1)
		mock.ExpectExec("UPDATE price_alerts SET is_triggered = TRUE WHERE id =").
			WithArgs(3).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery("SELECT a.id, a.symbol, a.target_price, a.direction, u.telegram_id FROM price_alerts").
			WillReturnRows(rows2)

		var mu sync.Mutex
		sendCalls := 0
		orig := alertNotifier
		alertNotifier = func(chatID int64, text string) error {
			time.Sleep(10 * time.Millisecond)
			mu.Lock()
			sendCalls++
			mu.Unlock()
			return nil
		}
		defer func() { alertNotifier = orig }()

		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				checkPriceAlerts([]Symbol{{Symbol: "ETHUSDT", Price: 3600.0}})
			}()
		}
		wg.Wait()

		assert.Equal(t, 1, sendCalls)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Background runPriceMonitorTick fetches prices and triggers alerts", func(t *testing.T) {
		origBybit := bybitBaseURL
		origNotifier := alertNotifier
		defer func() {
			bybitBaseURL = origBybit
			alertNotifier = origNotifier
		}()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"retCode":0,"retMsg":"OK","result":{"list":[{"symbol":"BTCUSDT","lastPrice":"98000.0"}]}}`))
		}))
		defer srv.Close()
		bybitBaseURL = srv.URL

		mock.ExpectExec("INSERT INTO coin_prices").
			WithArgs("BTCUSDT", 98000.0).
			WillReturnResult(sqlmock.NewResult(1, 1))
		rows := sqlmock.NewRows([]string{"id", "symbol", "target_price", "direction", "telegram_id"}).
			AddRow(4, "BTCUSDT", 97000.0, "above", Encrypt("777888", shift))
		mock.ExpectQuery("SELECT a.id, a.symbol, a.target_price, a.direction, u.telegram_id FROM price_alerts").
			WillReturnRows(rows)
		mock.ExpectExec("UPDATE price_alerts SET is_triggered = TRUE WHERE id =").
			WithArgs(4).
			WillReturnResult(sqlmock.NewResult(1, 1))

		var gotChat int64
		alertNotifier = func(chatID int64, text string) error {
			gotChat = chatID
			return nil
		}

		err := runPriceMonitorTick()
		assert.NoError(t, err)
		assert.Equal(t, int64(777888), gotChat)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestGenerateSecureToken(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 50; i++ {
		tok := generateSignUpToken()
		assert.Len(t, tok, 64)
		assert.False(t, seen[tok], "duplicate token generated")
		seen[tok] = true
	}
}
