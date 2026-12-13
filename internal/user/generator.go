package user

import "math/rand/v2"

var adjectives = []string{
	"Грустный", "Токсичный", "Анонимный", "Синий", "Голодный",
}

var nouns = []string{
	"Пельмень", "Кактус", "Дедлайн", "Бэкендер", "Соседский Кот",
}

func GenerateName() string {
	adj := adjectives[rand.IntN(len(adjectives))]
	noun := nouns[rand.IntN(len(nouns))]

	return adj + " " + noun
}
