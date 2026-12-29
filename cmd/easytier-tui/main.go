package main

import (
	"log"

	"github.com/easytier/easytier-tui/internal/app"
)

func main() {
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
