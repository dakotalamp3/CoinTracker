package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func submitTgIdHandler(w http.ResponseWriter, r *http.Request) {
	var requestData struct {
		TelegramID string `json:"telegram_id"`
		Login      string `json:"login"`
	}
	err := json.NewDecoder(r.Body).Decode(&requestData)
	if err != nil || requestData.TelegramID == "" || requestData.Login == "" {
		http.Error(w, "Unauthorized", http.StatusBadRequest)
		return
	}
	loginHash := BlindIndex(requestData.Login, shift)
	tgIDHash := BlindIndex(requestData.TelegramID, shift)
	originalTelegramID := requestData.TelegramID
	encryptedTelegramID := Encrypt(requestData.TelegramID, shift)

	var existingLoginHash string
	var existingUser User
	err = db.QueryRow("SELECT login_hash, telegram_id_token, telegram_id_token_del_time FROM users WHERE telegram_id_hash = ?", tgIDHash).Scan(&existingLoginHash, &existingUser.TelegramIDToken, &existingUser.TelegramIDTokenDelTime)

	if err == nil {
		if existingLoginHash != loginHash {
			http.Error(w, "TgIdAlreadyAnotherUser", http.StatusConflict)
			return
		}

		if existingUser.TelegramIDToken != nil && existingUser.TelegramIDTokenDelTime != nil {
			http.Error(w, "TgIdAlreadyAndHasToken", http.StatusConflict)
			return
		} else {
			http.Error(w, "TgIdAlreadyThisUser", http.StatusConflict)
			return
		}
	}

	TelegramIDToken := generateSignUpToken()

	chatID, err := strconv.ParseInt(originalTelegramID, 10, 64)
	if err != nil {
		http.Error(w, "TgError", http.StatusBadRequest)
		return
	}

	err = sendConfirmationLink(chatID, TelegramIDToken)
	if err != nil {
		http.Error(w, "TgError", http.StatusInternalServerError)
		return
	}

	TelegramIDTokenDelTime := time.Now().Add(time.Hour)

	_, err = db.Exec("UPDATE users SET telegram_id = ?, telegram_id_hash = ?, telegram_id_token = ?, telegram_id_token_del_time = ? WHERE login_hash = ?",
		encryptedTelegramID, tgIDHash, TelegramIDToken, TelegramIDTokenDelTime, loginHash)
	if err != nil {
		http.Error(w, "InternalServerError", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"message": "Telegram ID успешно привязан!"})
}

func sendConfirmationLink(chatID int64, token string) error {
	confirmationLink := fmt.Sprintf("%s/public/Profile.html?telegram_id_token=%s", domainURL, token)

	button := tgbotapi.NewInlineKeyboardButtonURL("Подтвердить Telegram ID", confirmationLink)
	keyboard := tgbotapi.NewInlineKeyboardMarkup(tgbotapi.NewInlineKeyboardRow(button))

	msg := tgbotapi.NewMessage(chatID, "Пожалуйста, подтвердите ваш Telegram ID, нажав на кнопку ниже:")
	msg.ReplyMarkup = keyboard

	_, err := bot.Send(msg)
	return err
}

func confirmTelegramIdTokenHandler(w http.ResponseWriter, r *http.Request) {
	var requestData struct {
		TelegramIDToken string `json:"telegram_id_token"`
	}

	if err := json.NewDecoder(r.Body).Decode(&requestData); err != nil || requestData.TelegramIDToken == "" {
		http.Error(w, "NoTelegramIDToken", http.StatusBadRequest)
		return
	}

	var user User
	err := db.QueryRow("SELECT login FROM users WHERE telegram_id_token = ? AND telegram_id_token_del_time > NOW()", requestData.TelegramIDToken).Scan(&user.Login)

	if err != nil {
		if err == sql.ErrNoRows {
			json.NewEncoder(w).Encode(map[string]bool{"success": false})
			return
		}
		http.Error(w, "InternalServerError", http.StatusInternalServerError)
		return
	}

	_, err = db.Exec("UPDATE users SET telegram_id_token = NULL, telegram_id_token_del_time = NULL WHERE telegram_id_token = ?", requestData.TelegramIDToken)
	if err != nil {
		http.Error(w, "InternalServerError", http.StatusInternalServerError)
		return
	}

	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func sendMessageTelegram(chatID int64, text string) error {
	msg := tgbotapi.NewMessage(chatID, text)
	msg.ParseMode = "Markdown"
	_, err := bot.Send(msg)
	return err
}