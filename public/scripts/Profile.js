document.addEventListener('DOMContentLoaded', function() {
    // Переключение бокового меню
    document.getElementById('menuToggle').addEventListener('click', function() {
        const sidebar = document.getElementById('sidebar');
        sidebar.classList.toggle('active');
    });

    checkAuthenticationAndLoadCoins();
    document.addEventListener('click', function(event) {
        const sidebar = document.getElementById('sidebar');
        const menuToggle = document.getElementById('menuToggle');

        if (!sidebar.contains(event.target) && !menuToggle.contains(event.target)) {
            sidebar.classList.remove('active');
        }
    });

    const urlParams = new URLSearchParams(window.location.search);
    const telegram_id_token = urlParams.get('telegram_id_token');

    if (telegram_id_token) {
        fetch(`/api/confirmTelegramIdToken`, {
            method: "POST",
            headers: {
                "Content-Type": "application/json"
            },
            body: JSON.stringify({ telegram_id_token: telegram_id_token })
        })
        .then(res => {
            if (!res.ok) {
                throw new Error("Ошибка при проверке токена");
            }
            return res.json();
        })
        .then(data => {
            // Если токен недействителен, перенаправляем на главную страницу
            if (!data.success) {
                alert("Токен просрочен или недействителен.");
                window.location.href = "/public/Profile.html"; 
            }
            window.location.href = "/public/Profile.html";
        })
        .catch(error => {
            console.error("Ошибка:", error);
            alert("Произошла ошибка при проверке токена.");
            window.location.href = "/public/Profile.html";
        });
    }    

    function checkAuthenticationAndLoadCoins() {
        fetch('/api/authenticate')
            .then(response => {
                if (!response.ok) {
                    // Если пользователь не аутентифицирован, перенаправляем на главную страницу
                    window.location.href = '/public/CoinTracker.html';
                    return;
                }
                return response.json();
            })
            .then(data => {
                if (data && data.success) {
                    displayData(data);
                }
            })
            .catch(error => {
                console.error("Ошибка при проверке аутентификации:", error);
                // В случае ошибки также перенаправляем на главную страницу
                window.location.href = '/public/CoinTracker.html';
            });
    }

    function displayData(data) {
        document.getElementById('login').value = data.login || ''; 
        document.getElementById('email').value = data.email || ''; 
        document.getElementById('telegram_id').value = data.telegram_id || ''; 
    }
    
});

new Vue({
    el: '#app',
    data: {

    },
    methods: {
        showNotification(message, type) {
            const notification = document.createElement('div');
            notification.className = `notification ${type}`;
            notification.innerText = message;

            document.getElementById('notifications').appendChild(notification);
            notification.style.display = 'block';

            setTimeout(() => {
                notification.style.display = 'none';
                notification.remove();
            }, 3000);
        },
        submitTgId() {
            const telegram_id = document.getElementById('telegram_id').value;
            const login = document.getElementById('login').value;
        
            fetch('/api/submitTgId', {
                method: 'POST',
                headers: {
                    'Content-Type': 'application/json',
                },
                body: JSON.stringify({
                    telegram_id: telegram_id,
                    login: login,
                }),
            })
            .then(response => {
                if (!response.ok) {
                    return response.text().then(text => {
                        if (text.includes('TgIdAlreadyAnotherUser')) {
                            return this.showNotification('Этот телеграмм id уже привязан к другому аккаунту', 'error');
                        } else if (text.includes('TgIdAlreadyAndHasToken')) {
                            return this.showNotification('На этот телеграмм id уже отправлена ссылка на подтверждение.', 'error');
                        } else if (text.includes('TgIdAlreadyThisUser')) {
                            return this.showNotification('Вы уже привязали телеграмм этот телеграмм id', 'success');
                        } else if (text.includes('TgError')) {
                            return this.showNotification('Телеграмм бот не смог отправить вам ссылку на подтверждение', 'error');
                        } else if (text.includes('Unauthorized')) {
                            window.location.href = '/public/CoinTracker.html';
                        } else if (text.includes('InternalServerError')) {
                            return this.showNotification('Ошибка сервера. Попробуйте позже.', 'error');
                        } else {
                            return this.showNotification('Неизвестная ошибка. Попробуйте снова.', 'error');
                        }
                    });
                } else {
                    this.showNotification('Подтвердите телеграмм id в боте!', 'success');
                }
            })
            .catch((error) => {
                console.error('Ошибка:', error);
                this.showNotification('Ошибка изменения телеграм id: ' + error.message, 'error');
            });
        }
    }
});