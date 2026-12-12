package main

import (
	"encoding/json"
	"fmt"
	"log"
	"mime"
	"net/http"
	"os"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func isSessionAuthorizedAndNotBanned(w http.ResponseWriter, r *http.Request) bool {
	session, err := store.Get(r, "session-name")
	if err != nil || session.Values["authenticated"] == nil || session.Values["authenticated"] == false {
		return false
	}
	login, ok := session.Values["userLogin"].(string)
	if !ok || login == "" {
		return false
	}
	var isBanned bool
	err = db.QueryRow("SELECT is_banned FROM users WHERE login_hash = ?", BlindIndex(login, shift)).Scan(&isBanned)
	if err != nil || isBanned {
		session.Options.MaxAge = -1
		session.Values = make(map[interface{}]interface{})
		session.Save(r, w)
		return false
	}
	return true
}

func userPageHandler(w http.ResponseWriter, r *http.Request) {
	if !isSessionAuthorizedAndNotBanned(w, r) {
		http.Redirect(w, r, "/public/CoinTracker.html", http.StatusFound)
		return
	}
	http.ServeFile(w, r, "./public/User.html")
}

func adminPageHandler(w http.ResponseWriter, r *http.Request) {
	if !isSessionAuthorizedAndNotBanned(w, r) {
		http.Redirect(w, r, "/public/CoinTracker.html", http.StatusFound)
		return
	}
	http.ServeFile(w, r, "./public/Admin.html")
}

func profilePageHandler(w http.ResponseWriter, r *http.Request) {
	if !isSessionAuthorizedAndNotBanned(w, r) {
		http.Redirect(w, r, "/public/CoinTracker.html", http.StatusFound)
		return
	}
	http.ServeFile(w, r, "./public/Profile.html")
}

func main() {
	mime.AddExtensionType(".css", "text/css")
	mime.AddExtensionType(".js", "application/javascript")
	mime.AddExtensionType(".png", "image/png")
	mime.AddExtensionType(".jpg", "image/jpeg")
	mime.AddExtensionType(".svg", "image/svg+xml")

	initDB()
	defer db.Close()

	go schedulePredictions()
	go schedulePriceMonitoring(1 * time.Minute)

	botToken := os.Getenv("TELEGRAM_BOT_TOKEN")
	if botToken == "" {
		log.Println("Предупреждение: переменная окружения TELEGRAM_BOT_TOKEN не задана, Telegram-бот отключён")
	} else {
		var err error
		bot, err = tgbotapi.NewBotAPI(botToken)
		if err != nil {
			log.Panic(err)
		}

		u := tgbotapi.NewUpdate(0)
		u.Timeout = 60
		updates := bot.GetUpdatesChan(u)
		go func() {
			for update := range updates {
				if update.Message == nil {
					continue
				}

				switch update.Message.Text {
				case "/start":
					sendMessageTelegram(update.Message.Chat.ID, "Добро пожаловать в бота! Используйте /help для получения списка команд.")
				case "/help":
					helpMessage := "Доступные команды:\n" +
						"/start - Запустить бота\n" +
						"/help - Получить список команд\n" +
						"/getmyid - Получить ваш Telegram ID\n" +
						"/aboutas - Узнать о CoinTracker"
					sendMessageTelegram(update.Message.Chat.ID, helpMessage)
				case "/getmyid":
					userID := update.Message.Chat.ID
					sendMessageTelegram(update.Message.Chat.ID, fmt.Sprintf("Ваш ID: %d", userID))
				case "/aboutas":
					aboutMessage := "CoinTracker - это сайт, который позволяет сохранять выбранные криптомонеты и получать на них прогноз через Telegram бота. Узнайте больше на нашем сайте: [CoinTracker](https://cointracker.io)"
					sendMessageTelegram(update.Message.Chat.ID, aboutMessage)
				default:
					sendMessageTelegram(update.Message.Chat.ID, "Неизвестная команда. Используйте /help для получения списка доступных команд.")
				}
			}
		}()
	}

	http.HandleFunc("/public/User.html", userPageHandler)
	http.HandleFunc("/public/Admin.html", adminPageHandler)
	http.HandleFunc("/public/Profile.html", profilePageHandler)
	http.Handle("/public/", http.StripPrefix("/public/", http.FileServer(http.Dir("./public"))))

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/public/CoinTracker.html", http.StatusFound)
	})

	http.HandleFunc("/api/checkToken", handleCheckToken)
	http.HandleFunc("/SignUp", registerHandler)
	http.HandleFunc("/LogIn", logInHandler)
	http.HandleFunc("/Recovery", recoveryHandler)
	http.HandleFunc("/api/confirmRecoveryToken", confirmRecoveryTokenHandler)
	http.HandleFunc("/api/SubmitRecovery", SubmitRecoveryTokenHandler)
	http.HandleFunc("/api/checkCookie", handleCheckCookie)
	http.HandleFunc("/api/authenticate", handleAuthentication)
	http.HandleFunc("/api/authenticateAdmin", handleAuthentication)
	http.HandleFunc("/api/logout", logoutHandler)
	http.HandleFunc("/api/submitTgId", submitTgIdHandler)
	http.HandleFunc("/api/confirmTelegramIdToken", confirmTelegramIdTokenHandler)
	
	http.HandleFunc("/api/symbols", func(w http.ResponseWriter, r *http.Request) {
		apiKey := os.Getenv("BYBIT_API_KEY")
		category := "spot"
		symbols, err := FetchAndPrintSymbols(apiKey, category)
		if err != nil {
			http.Error(w, fmt.Sprintf("Ошибка: %v", err), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(symbols)
	})
	
	http.HandleFunc("/api/saveCoin", saveCoinHandler)
	http.HandleFunc("/api/removeCoin", removeCoinHandler)
	http.HandleFunc("/api/alerts", alertsHandler)
	
	http.HandleFunc("/api/currentPrices", func(w http.ResponseWriter, r *http.Request) {
		apiKey := os.Getenv("BYBIT_API_KEY")
		category := "spot"
		symbols, err := FetchAndPrintSymbols(apiKey, category)
		if err != nil {
			http.Error(w, fmt.Sprintf("Ошибка: %v", err), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(symbols)
	})

	http.HandleFunc("/BlockUser", BanUserHandler)
	http.HandleFunc("/UnBlockUser", UnBanUserHandler)
	http.HandleFunc("/AddAdmin", AddAdminHandler)
	http.HandleFunc("/DeleteAdmin", DeleteAdminHandler)
	http.HandleFunc("/api/gemini", geminiHandler)

	go cleanUpExpiredTokens()

	port := os.Getenv("SERVER_PORT")
	if port == "" {
		port = "25539"
	}

	fmt.Printf("Сервер успешно запущен: %s\n", domainURL)
	log.Fatal(http.ListenAndServe("0.0.0.0:"+port, nil))
}