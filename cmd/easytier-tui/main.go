package main

import (
	"log"

	"github.com/easytier/easytier-tui/internal/app"
	"github.com/easytier/easytier-tui/internal/tui"
)

func main() {
	controller, err := app.New()
	if err != nil {
		log.Fatal(err)
	}
	if err := tui.Run(controller); err != nil {
		log.Fatal(err)
	}
}
