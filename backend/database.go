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
	if err := initSchema(db); err != nil {
		log.Printf("Предупреждение при инициализации схемы БД: %v", err)
	}
	log.Println("Успешное подключение к базе данных MySQL")
}

func initSchema(conn *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id INT AUTO_INCREMENT PRIMARY KEY,
			login VARCHAR(255) NOT NULL,
			login_hash VARCHAR(64) NOT NULL UNIQUE,
			email VARCHAR(255) NOT NULL,
			email_hash VARCHAR(64) NOT NULL UNIQUE,
			password VARCHAR(100) NOT NULL,
			telegram_id TEXT NULL,
			telegram_id_hash VARCHAR(64) NULL,
			is_banned BOOLEAN DEFAULT FALSE,
			ban_date TIMESTAMP NULL,
			banned_by VARCHAR(255) NULL,
			ban_reason TEXT NULL,
			unban_date TIMESTAMP NULL,
			unbanned_by VARCHAR(255) NULL,
			unban_reason TEXT NULL,
			is_admin BOOLEAN DEFAULT FALSE,
			admin_add_date TIMESTAMP NULL,
			admin_added_by VARCHAR(255) NULL,
			admin_add_reason TEXT NULL,
			admin_remove_date TIMESTAMP NULL,
			admin_removed_by VARCHAR(255) NULL,
			admin_remove_reason TEXT NULL,
			super_admin BOOLEAN DEFAULT FALSE,
			sign_up_token VARCHAR(255) NULL,
			sign_up_token_del_time TIMESTAMP NULL,
			recovery_token VARCHAR(255) NULL,
			recovery_token_del_time TIMESTAMP NULL,
			coins_list JSON NOT NULL,
			telegram_id_token VARCHAR(255) NULL,
			telegram_id_token_del_time TIMESTAMP NULL
		)`,
		`CREATE TABLE IF NOT EXISTS coin_prices (
			id INT AUTO_INCREMENT PRIMARY KEY,
			symbol VARCHAR(32) NOT NULL,
			price DOUBLE NOT NULL,
			timestamp TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS price_alerts (
			id INT AUTO_INCREMENT PRIMARY KEY,
			login_hash VARCHAR(64) NOT NULL,
			symbol VARCHAR(32) NOT NULL,
			target_price DOUBLE NOT NULL,
			direction VARCHAR(10) NOT NULL,
			is_triggered BOOLEAN DEFAULT FALSE,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
	}
	for _, s := range stmts {
		if _, err := conn.Exec(s); err != nil {
			return err
		}
	}
	return nil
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
