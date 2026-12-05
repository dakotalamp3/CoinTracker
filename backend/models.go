package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/gorilla/sessions"
)

type User struct {
	Login                  string     `json:"login"`
	Email                  string     `json:"email"`
	Password               string     `json:"password"`
	TelegramID             *string    `json:"telegram_id"`
	IsBanned               bool       `json:"is_banned"`
	BanDate                *time.Time `json:"ban_date"`
	BannedBy               *string    `json:"banned_by"`
	BanReason              *string    `json:"ban_reason"`
	UnBanDate              *time.Time `json:"unban_date"`
	UnBannedBy             *string    `json:"unbanned_by"`
	UnBanReason            *string    `json:"unban_reason"`
	IsAdmin                bool       `json:"is_admin"`
	AdminAddDate           *time.Time `json:"admin_add_date"`
	AdminAddedBy           *string    `json:"admin_added_by"`
	AdminAddReason         *string    `json:"admin_add_reason"`
	AdminRemoveDate        *time.Time `json:"admin_remove_date"`
	AdminRemovedBy         *string    `json:"admin_removed_by"`
	AdminRemoveReason      *string    `json:"admin_remove_reason"`
	SuperAdmin             bool       `json:"super_admin"`
	SignUpToken            *string    `json:"sign_up_token"`
	SignUpTokenDelTime     *time.Time `json:"sign_up_token_del_time"`
	RecoveryToken          *string    `json:"recovery_token"`
	RecoveryTokenDelTime   *time.Time `json:"recovery_token_del_time"`
	CoinsList              []string   `json:"coins_list"`
	TelegramIDToken        *string    `json:"telegram_id_token"`
	TelegramIDTokenDelTime *time.Time `json:"telegram_id_token_del_time"`
	RememberMe             bool       `json:"rememberMe"`
}

type RecaptchaResponse struct {
	Success     bool     `json:"success"`
	ChallengeTS string   `json:"challenge_ts"`
	Hostname    string   `json:"hostname"`
	Score       float64  `json:"score"`
	Action      string   `json:"action"`
	ErrorCodes  []string `json:"error-codes"`
}

type RequestBody struct {
	Input   string   `json:"input"`
	History []string `json:"history"`
}

type GeminiResponse struct {
	Response string `json:"response"`
	Error    string `json:"error,omitempty"`
}

type FloatString float64

func (f *FloatString) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		value, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return err
		}
		*f = FloatString(value)
		return nil
	}

	var num float64
	if err := json.Unmarshal(b, &num); err != nil {
		return err
	}
	*f = FloatString(num)
	return nil
}

type Symbol struct {
	Symbol string      `json:"symbol"`
	Price  FloatString `json:"price"`
}

type Response struct {
	RetCode int    `json:"retCode"`
	RetMsg  string `json:"retMsg"`
	Result  struct {
		List []struct {
			Symbol string      `json:"symbol"`
			Price  FloatString `json:"lastPrice"`
		} `json:"list"`
	} `json:"result"`
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

var db *sql.DB
var store = sessions.NewCookieStore([]byte(getEnv("SESSION_SECRET", "dev-session-secret-change-in-prod")))
var bot *tgbotapi.BotAPI

var httpClient = &http.Client{
	Timeout: 10 * time.Second,
}

var (
	domainURL    = getEnv("DOMAIN_URL", "http://localhost:25539")
	secretKey    = getEnv("RECAPTCHA_SECRET", "")
	shift        = getEnv("ENCRYPTION_KEY", "dev-encryption-key-change-in-prod")
	bybitBaseURL = getEnv("BYBIT_BASE_URL", "https://api.bybit.com")
	workerURL    = getEnv("WORKER_URL", "https://cointracker.kirill-tsyganov.workers.dev")
	geminiURL    = getEnv("GEMINI_URL", "http://friday-assistant.ru/generate")
)
