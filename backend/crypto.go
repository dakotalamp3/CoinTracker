package main

import (
    "bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"
)

// Добавь структуры для общения с воркером
type PredictionRequest struct {
	Prices []float64 `json:"prices"`
}

type PredictionResponse struct {
	ProbUp         float64 `json:"probUp"`
	PredictedPrice float64 `json:"predictedPrice"`
	ReturnPred     float64 `json:"returnPred"`
	Error          string  `json:"error"`
}


func FetchAndPrintSymbols(apiKey string, category string) ([]Symbol, error) {
	url := fmt.Sprintf("%s/v5/market/tickers?category=%s", bybitBaseURL, category)

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("создания запроса: %v", err)
	}

	if apiKey != "" {
		req.Header.Add("X-BYBIT-APIKEY", apiKey)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("выполнения запроса: %v", err)
	}
	defer resp.Body.Close()

	body, err := ioutil.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("чтения ответа: %v", err)
	}

	var response Response
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("декодирования JSON: %v", err)
	}

	if response.RetCode != 0 {
		return nil, fmt.Errorf("API: %s", response.RetMsg)
	}

	var symbols []Symbol
	for _, coin := range response.Result.List {
		symbols = append(symbols, Symbol{
			Symbol: coin.Symbol,
			Price:  coin.Price,
		})
		_, err := db.Exec("INSERT INTO coin_prices (symbol, price) VALUES (?, ?)", coin.Symbol, float64(coin.Price))
		if err != nil {
			log.Printf("Ошибка сохранения цены %s: %v", coin.Symbol, err)
		}
	}

	checkPriceAlerts(symbols)
	return symbols, nil
}
func predictPrice(symbol string) (string, error) {
	var prices []float64
    // Нам нужно 21+ значение для окна в 20 элементов (согласно коду заказчика)
	rows, err := db.Query("SELECT price FROM coin_prices WHERE symbol = ? ORDER BY timestamp DESC LIMIT 30", symbol)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	for rows.Next() {
		var price float64
		if err := rows.Scan(&price); err != nil {
			return "", err
		}
		prices = append(prices, price)
	}

	if len(prices) < 21 {
		return "Недостаточно данных (нужно минимум 21 цена)", nil
	}

	// Отправляем данные воркеру
	reqBody, _ := json.Marshal(PredictionRequest{Prices: prices})
	resp, err := httpClient.Post(workerURL, "application/json", bytes.NewBuffer(reqBody))
	if err != nil {
		return "", fmt.Errorf("ошибка запроса к нейросети: %v", err)
	}
	defer resp.Body.Close()

	var result PredictionResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("ошибка парсинга ответа: %v", err)
	}

	if result.Error != "" {
		return "", fmt.Errorf("ошибка воркера: %s", result.Error)
	}

	// Формируем сообщение на основе вероятности (ProbUp)
	direction := "📉 Снижение"
	emoji := "🔻"
	if result.ProbUp > 0.5 {
		direction = "📈 Рост"
		emoji = "🚀"
	}

	return fmt.Sprintf(
		"%s Прогноз для %s: %s\nВероятность: %.1f%%\nЦель: %.2f",
		emoji, symbol, direction, result.ProbUp*100, result.PredictedPrice,
	), nil
}

func schedulePredictions() {
    // 1. ЗАПУСКАЕМ СРАЗУ (для теста, не дожидаясь 24 часов)
    log.Println("[INIT] Запуск тестового цикла прогнозов...")
    go runPredictionCycle() 

    // 2. УСТАНАВЛИВАЕМ ТАЙМЕР НА БУДУЩЕЕ
    ticker := time.NewTicker(24 * time.Hour)
    defer ticker.Stop()

    for range ticker.C {
        runPredictionCycle()
    }
}

// runPriceMonitorTick выполняет один цикл фонового опроса Bybit API и проверки пороговых алертов.
func runPriceMonitorTick() error {
	apiKey := os.Getenv("BYBIT_API_KEY")
	symbols, err := FetchAndPrintSymbols(apiKey, "spot")
	if err != nil {
		log.Printf("[МОНИТОРИНГ ЦЕН] Ошибка опроса Bybit API: %v", err)
		return err
	}
	log.Printf("[МОНИТОРИНГ ЦЕН] Обновлено %d котировок, проверка алертов завершена", len(symbols))
	return nil
}

// schedulePriceMonitoring периодически опрашивает котировки в отдельной горутине,
// обеспечивая срабатывание пороговых уведомлений независимо от активности веб-клиентов.
func schedulePriceMonitoring(interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	log.Printf("[МОНИТОРИНГ ЦЕН] Фоновый опрос котировок запущен (интервал: %v)", interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for range ticker.C {
		_ = runPriceMonitorTick()
	}
}

func runPredictionCycle() {
    log.Println("=== Начало цикла прогнозирования ===")

    // Получаем список монет, по которым есть данные
    rows, err := db.Query("SELECT DISTINCT symbol FROM coin_prices ORDER BY symbol LIMIT 5")
    if err != nil {
        log.Println("Ошибка получения символов из БД:", err)
        return // Тут нельзя писать continue, так как мы еще не в цикле
    }
    defer rows.Close()

    var symbols []string
    for rows.Next() {
        var symbol string
        if err := rows.Scan(&symbol); err != nil {
            log.Println("Ошибка сканирования символа:", err)
            continue
        }
        symbols = append(symbols, symbol)
    }

    log.Printf("Найдено монет для анализа: %d (%v)", len(symbols), symbols)

    for _, symbol := range symbols {
        log.Printf("--- Обработка %s ---", symbol)
        
        // 1. Получаем прогноз от воркера Cloudflare
        prediction, err := predictPrice(symbol)
        if err != nil {
            log.Printf("Ошибка прогноза для %s: %v", symbol, err)
            continue
        }

        log.Printf("Результат нейросети для %s: %s", symbol, prediction)

        // 2. Ищем пользователей, у которых эта монета в списке
        userRows, err := db.Query(`
				SELECT telegram_id 
				FROM users 
				WHERE JSON_CONTAINS(coins_list, JSON_QUOTE(?))
				LIMIT 5
			`, symbol)
        if err != nil {
            log.Printf("Ошибка поиска пользователей для %s: %v", symbol, err)
            continue
        }

        var telegramIDs []string
        for userRows.Next() {
            var tgID sql.NullString
            if err := userRows.Scan(&tgID); err != nil {
                continue
            }
            if tgID.Valid {
                telegramIDs = append(telegramIDs, tgID.String)
            }
        }
        userRows.Close()

        log.Printf("Найдено подписчиков на %s: %d", symbol, len(telegramIDs))

        // 3. Рассылаем сообщения
        for _, encryptedID := range telegramIDs {
            decryptedID := caesarDecrypt(encryptedID, shift)
            chatID, err := strconv.ParseInt(decryptedID, 10, 64)
            if err != nil {
                log.Printf("Ошибка ID %s: %v", encryptedID, err)
                continue
            }

            msg := fmt.Sprintf("[AI Прогноз]\n%s", prediction)
            if err := sendMessageTelegram(chatID, msg); err != nil {
                log.Printf("ТГ ошибка для %d: %v", chatID, err)
            } else {
                log.Printf("Сообщение успешно отправлено пользователю %d", chatID)
            }
            time.Sleep(500 * time.Millisecond) // защита от спам-фильтра ТГ
        }
    }
    log.Println("=== Цикл прогнозирования завершен ===")
}

func saveCoinHandler(w http.ResponseWriter, r *http.Request) {
	var requestData struct {
		Symbol string `json:"symbol"`
	}

	err := json.NewDecoder(r.Body).Decode(&requestData)
	if err != nil || requestData.Symbol == "" {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}

	session, err := store.Get(r, "session-name")
	if err != nil || session.Values["authenticated"] == nil || session.Values["authenticated"] == false {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	userLogin := session.Values["userLogin"].(string)
	loginHash := BlindIndex(userLogin, shift)

	var coinsJSON []byte
	var isBanned bool
	err = db.QueryRow("SELECT coins_list, is_banned FROM users WHERE login_hash = ?", loginHash).Scan(&coinsJSON, &isBanned)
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

	var coinsList []string
	if len(coinsJSON) > 0 {
		json.Unmarshal(coinsJSON, &coinsList)
	}

	exists := false
	for _, c := range coinsList {
		if c == requestData.Symbol {
			exists = true
			break
		}
	}

	if !exists {
		coinsList = append(coinsList, requestData.Symbol)
		newJSON, _ := json.Marshal(coinsList)
		_, err = db.Exec("UPDATE users SET coins_list = ? WHERE login_hash = ?", string(newJSON), loginHash)
		if err != nil {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"message": "Coin saved successfully"})
}

func removeCoinHandler(w http.ResponseWriter, r *http.Request) {
	var requestData struct {
		Symbol string `json:"symbol"`
	}

	err := json.NewDecoder(r.Body).Decode(&requestData)
	if err != nil || requestData.Symbol == "" {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}

	session, err := store.Get(r, "session-name")
	if err != nil || session.Values["authenticated"] == nil || session.Values["authenticated"] == false {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	userLogin := session.Values["userLogin"].(string)
	loginHash := BlindIndex(userLogin, shift)

	var coinsJSON []byte
	var isBanned bool
	err = db.QueryRow("SELECT coins_list, is_banned FROM users WHERE login_hash = ?", loginHash).Scan(&coinsJSON, &isBanned)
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

	var coinsList []string
	if len(coinsJSON) > 0 {
		json.Unmarshal(coinsJSON, &coinsList)
	}

	var newList []string
	for _, c := range coinsList {
		if c != requestData.Symbol {
			newList = append(newList, c)
		}
	}
	if newList == nil {
		newList = []string{}
	}

	newJSON, _ := json.Marshal(newList)
	_, err = db.Exec("UPDATE users SET coins_list = ? WHERE login_hash = ?", string(newJSON), loginHash)
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"message": "Coin removed successfully"})
}