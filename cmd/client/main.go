package main

import (
	"log"

	"github.com/Kamyab7/MorphNet/internal/desktop"
)

func main() {
	if err := desktop.Run(); err != nil {
		log.Fatal(err)
	}
}
