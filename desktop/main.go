package main

import (
	"embed"
	"log"

	"github.com/Kamyab7/MorphNet/desktop/backend"
	"github.com/Kamyab7/MorphNet/protocol"
	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	registry := &protocol.Registry{}
	// Register custom protocol factories here as well as on the server.
	service := backend.NewService(registry)
	app := application.New(application.Options{
		Name:        "MorphNet",
		Description: "MorphNet control client",
		Services:    []application.Service{application.NewService(service)},
		Assets:      application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		Mac:         application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "MorphNet",
		Width: 360, Height: 500, MinWidth: 320, MinHeight: 480,
		BackgroundColour: application.NewRGB(16, 20, 23),
		URL:              "/",
	})
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
