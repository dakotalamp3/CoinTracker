#!/bin/bash
cd /home/container || exit

# 1. ПРИНУДИТЕЛЬНО УБИВАЕМ СТАРЫЙ ПРОЦЕСС
pkill -9 server

# 2. УДАЛЯЕМ СТАРЫЙ БИНАРНИК (чтобы точно пересобралось)
rm -f server

# 3. Настройки памяти
export GOMEMLIMIT=180MiB
export GOGC=20
export GOSUMDB=off
export GOCACHE=/home/container/.go_cache/build
export GOMODCACHE=/home/container/.go_cache/mod

echo "Начинаю ПЕРЕСБОРКУ сервера..."

# 4. Компиляция. Собираем всё из папки backend и кладем бинарник в корень
cd backend
CGO_ENABLED=0 go build -v -p 1 -ldflags="-s -w" -o ../server .
cd ..

if [ ! -f "server" ]; then
    echo "Ошибка компиляции!"
    exit 1
fi

echo "Сборка готова! Запускаю новый бинарник..."
chmod +x server
./server