package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/smtp"
	"net/url"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

func verifyRecaptcha(recaptchaResponse string) (bool, error) {
	resp, err := httpClient.PostForm("https://www.google.com/recaptcha/api/siteverify",
		url.Values{
			"secret":   {secretKey},
			"response": {recaptchaResponse},
		})
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	var recaptchaResp RecaptchaResponse
	if err := json.NewDecoder(resp.Body).Decode(&recaptchaResp); err != nil {
		return false, err
	}

	return recaptchaResp.Success, nil
}

func sendMessageEmail(email, subject, body string) error {
	smtpHost := getEnv("SMTP_HOST", "smtp.yandex.ru")
	smtpPort := getEnv("SMTP_PORT", "587")
	username := getEnv("SMTP_USER", "")
	password := getEnv("SMTP_PASSWORD", "")

	isLocalSMTP := smtpHost == "127.0.0.1" || smtpHost == "localhost"
	if username == "" || (password == "" && !isLocalSMTP) {
		return fmt.Errorf("SMTP учётные данные не заданы в переменных окружения")
	}

	subject = "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(subject)) + "?="

	msg := []byte("From: " + username + "\r\n" +
		"To: " + email + "\r\n" +
		"Subject: " + subject + "\r\n" +
		"\r\n" +
		body + "\r\n")

	var auth smtp.Auth
	if password != "" {
		auth = smtp.PlainAuth("", username, password, smtpHost)
	}

	err := smtp.SendMail(smtpHost+":"+smtpPort, auth, username, []string{email}, msg)
	if err != nil {
		return fmt.Errorf("Ошибка при отправке: %w", err)
	}

	return nil
}

// generateSignUpToken генерирует криптографически стойкий 256-битный токен (64 hex-символа)
// с использованием crypto/rand для подтверждения регистрации, сброса пароля и привязки Telegram.
func generateSignUpToken() string {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

func isPasswordStrong(password string) bool {
	if len(password) < 8 {
		return false
	}
	hasUpper := false
	hasLower := false
	hasDigit := false

	for _, char := range password {
		switch {
		case char >= 'A' && char <= 'Z':
			hasUpper = true
		case char >= 'a' && char <= 'z':
			hasLower = true
		case char >= '0' && char <= '9':
			hasDigit = true
		}
	}

	return hasUpper && hasLower && hasDigit
}

func hashPassword(password string) (string, error) {
	bytes, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(bytes), err
}

func deriveAESKey(key string) []byte {
	sum := sha256.Sum256([]byte(key + ":aes-gcm"))
	return sum[:]
}

func deriveHMACKey(key string) []byte {
	sum := sha256.Sum256([]byte(key + ":blind-index"))
	return sum[:]
}

// Encrypt шифрует строку методом AES-256-GCM со случайным 12-байтным nonce (crypto/rand).
func Encrypt(plaintext, key string) string {
	aesKey := deriveAESKey(key)
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ""
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return ""
	}

	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed)
}

// BlindIndex вычисляет детерминированный HMAC-SHA256 индекс для точного поиска по зашифрованным полям в БД.
func BlindIndex(plaintext, key string) string {
	mac := hmac.New(sha256.New, deriveHMACKey(key))
	mac.Write([]byte(plaintext))
	return hex.EncodeToString(mac.Sum(nil))
}

// caesarDecrypt расшифровывает данные, зашифрованные методом AES-256-GCM со случайным nonce.
func caesarDecrypt(ciphertext, key string) string {
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return ""
	}
	aesKey := deriveAESKey(key)
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ""
	}
	nonceSize := gcm.NonceSize()
	if len(raw) < nonceSize {
		return ""
	}
	nonce, data := raw[:nonceSize], raw[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, data, nil)
	if err != nil {
		return ""
	}
	return string(plaintext)
}

func isEmail(input string) bool {
	return strings.Contains(input, "@") && strings.Contains(input, ".")
}

func joinHistory(history []string) string {
	return fmt.Sprintf("%s", history)
}
