package main

import (
	"database/sql"
	"log"
	"os"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func initDB() {
	var err error
	connStr := os.Getenv("DB_DSN")
	if connStr == "" {
		log.Fatal("Переменная окружения DB_DSN не задана")
	}
	db, err = sql.Open("mysql", connStr)
	if err != nil {
		log.Fatal("Ошибка подключения к БД:", err)
	}

	err = db.Ping()
	if err != nil {
		log.Fatal("База данных недоступна:", err)
	}
	log.Println("Успешное подключение к базе данных MySQL")
}

func cleanUpExpiredTokens() {
	log.Println("Фоновый процесс очистки токенов запущен.")
	for {
		time.Sleep(5 * time.Minute)

		now := time.Now()

		res, err := db.Exec("DELETE FROM users WHERE sign_up_token IS NOT NULL AND sign_up_token <> '' AND sign_up_token_del_time < ?", now)
		if err != nil {
			log.Println("Ошибка при очистке регистраций:", err)
		} else {
			rows, _ := res.RowsAffected()
			if rows > 0 {
				log.Printf("[ОЧИСТКА] Удалено %d неподтвержденных аккаунтов.", rows)
			}
		}

		resRec, err := db.Exec("UPDATE users SET recovery_token = NULL, recovery_token_del_time = NULL WHERE recovery_token IS NOT NULL AND recovery_token_del_time < ?", now)
		if err == nil {
			rows, _ := resRec.RowsAffected()
			if rows > 0 {
				log.Printf("[ОЧИСТКА] Сброшено %d просроченных токенов восстановления.", rows)
			}
		}

		resTg, err := db.Exec("UPDATE users SET telegram_id = NULL, telegram_id_hash = NULL, telegram_id_token = NULL, telegram_id_token_del_time = NULL WHERE telegram_id_token IS NOT NULL AND telegram_id_token_del_time < ?", now)
		if err == nil {
			rows, _ := resTg.RowsAffected()
			if rows > 0 {
				log.Printf("[ОЧИСТКА] Сброшено %d токенов Telegram.", rows)
			}
		}
	}
}
