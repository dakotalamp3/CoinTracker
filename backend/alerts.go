package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

var alertCheckMu sync.Mutex

type PriceAlert struct {
	ID          int     `json:"id"`
	Symbol      string  `json:"symbol"`
	TargetPrice float64 `json:"target_price"`
	Direction   string  `json:"direction"`
	IsTriggered bool    `json:"is_triggered"`
}

// alertNotifier позволяет подменять отправку в Telegram в автоматизированных тестах.
var alertNotifier = func(chatID int64, text string) error {
	if bot == nil {
		log.Printf("[ALERT DRY-RUN] chatID=%d: %s", chatID, text)
		return nil
	}
	return sendMessageTelegram(chatID, text)
}

func alertsHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		createAlertHandler(w, r)
	case http.MethodGet:
		getAlertsHandler(w, r)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func createAlertHandler(w http.ResponseWriter, r *http.Request) {
	session, err := store.Get(r, "session-name")
	if err != nil || session.Values["authenticated"] == nil || session.Values["authenticated"] == false {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	userLogin := session.Values["userLogin"].(string)
	loginHash := BlindIndex(userLogin, shift)

	var isBanned bool
	err = db.QueryRow("SELECT is_banned FROM users WHERE login_hash = ?", loginHash).Scan(&isBanned)
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	if isBanned {
		session.Options.MaxAge = -1
		session.Values = make(map[interface{}]interface{})
		session.Save(r, w)
		http.Error(w, "UserIsBanned", http.StatusForbidden)
		return
	}

	var req struct {
		Symbol      string  `json:"symbol"`
		TargetPrice float64 `json:"target_price"`
		Direction   string  `json:"direction"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	req.Symbol = strings.ToUpper(strings.TrimSpace(req.Symbol))
	req.Direction = strings.ToLower(strings.TrimSpace(req.Direction))
	if req.Symbol == "" || req.TargetPrice <= 0 || (req.Direction != "above" && req.Direction != "below") {
		http.Error(w, "InvalidAlertParameters", http.StatusBadRequest)
		return
	}

	_, err = db.Exec(
		"INSERT INTO price_alerts (login_hash, symbol, target_price, direction, is_triggered) VALUES (?, ?, ?, ?, FALSE)",
		loginHash, req.Symbol, req.TargetPrice, req.Direction,
	)
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"message":      "Alert created successfully",
		"symbol":       req.Symbol,
		"target_price": req.TargetPrice,
		"direction":    req.Direction,
	})
}

func getAlertsHandler(w http.ResponseWriter, r *http.Request) {
	session, err := store.Get(r, "session-name")
	if err != nil || session.Values["authenticated"] == nil || session.Values["authenticated"] == false {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	userLogin := session.Values["userLogin"].(string)
	loginHash := BlindIndex(userLogin, shift)

	var isBanned bool
	err = db.QueryRow("SELECT is_banned FROM users WHERE login_hash = ?", loginHash).Scan(&isBanned)
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	if isBanned {
		session.Options.MaxAge = -1
		session.Values = make(map[interface{}]interface{})
		session.Save(r, w)
		http.Error(w, "UserIsBanned", http.StatusForbidden)
		return
	}

	rows, err := db.Query("SELECT id, symbol, target_price, direction, is_triggered FROM price_alerts WHERE login_hash = ?", loginHash)
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	alerts := []PriceAlert{}
	for rows.Next() {
		var a PriceAlert
		if err := rows.Scan(&a.ID, &a.Symbol, &a.TargetPrice, &a.Direction, &a.IsTriggered); err == nil {
			alerts = append(alerts, a)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(alerts)
}

// checkPriceAlerts проверяет активные пороговые алерты по актуальным котировкам
// и отправляет уведомления в Telegram при достижении целевой цены.
// Защищена мьютексом от повторной отправки при конкурентных вызовах; статус
// is_triggered обновляется только после успешной доставки уведомления.
func checkPriceAlerts(symbols []Symbol) int {
	if db == nil || len(symbols) == 0 {
		return 0
	}
	alertCheckMu.Lock()
	defer alertCheckMu.Unlock()

	priceMap := make(map[string]float64, len(symbols))
	for _, s := range symbols {
		priceMap[s.Symbol] = float64(s.Price)
	}

	rows, err := db.Query(`
		SELECT a.id, a.symbol, a.target_price, a.direction, u.telegram_id
		FROM price_alerts a
		JOIN users u ON a.login_hash = u.login_hash
		WHERE a.is_triggered = FALSE AND u.is_banned = FALSE
	`)
	if err != nil {
		log.Printf("Ошибка выборки пороговых алертов: %v", err)
		return 0
	}
	defer rows.Close()

	type pendingAlert struct {
		id          int
		symbol      string
		targetPrice float64
		direction   string
		tgID        sql.NullString
	}
	var pending []pendingAlert
	for rows.Next() {
		var p pendingAlert
		if err := rows.Scan(&p.id, &p.symbol, &p.targetPrice, &p.direction, &p.tgID); err == nil {
			pending = append(pending, p)
		}
	}

	triggeredCount := 0
	for _, p := range pending {
		currentPrice, ok := priceMap[p.symbol]
		if !ok {
			continue
		}
		hit := (p.direction == "above" && currentPrice >= p.targetPrice) ||
			(p.direction == "below" && currentPrice <= p.targetPrice)
		if !hit {
			continue
		}

		if !p.tgID.Valid || p.tgID.String == "" {
			log.Printf("Пропуск алерта %d: Telegram ID пользователя не привязан", p.id)
			continue
		}
		decryptedID := caesarDecrypt(p.tgID.String, shift)
		chatID, err := strconv.ParseInt(decryptedID, 10, 64)
		if err != nil {
			log.Printf("Ошибка расшифровки Telegram ID для алерта %d: %v", p.id, err)
			continue
		}

		cond := ">="
		if p.direction == "below" {
			cond = "<="
		}
		msg := fmt.Sprintf("Алерт цены %s: текущая цена %.2f (условие %s %.2f)", p.symbol, currentPrice, cond, p.targetPrice)
		if err := alertNotifier(chatID, msg); err != nil {
			log.Printf("Ошибка отправки алерта %d в Telegram (chatID=%d): %v", p.id, chatID, err)
			continue
		}

		res, err := db.Exec("UPDATE price_alerts SET is_triggered = TRUE WHERE id = ? AND is_triggered = FALSE", p.id)
		if err != nil {
			log.Printf("Ошибка обновления статуса алерта %d: %v", p.id, err)
			continue
		}
		if affected, err := res.RowsAffected(); err == nil && affected == 0 {
			continue
		}
		triggeredCount++
	}
	return triggeredCount
}
