package desktop

import (
	"errors"
	"github.com/Kamyab7/MorphNet/internal/protocol"
	"github.com/Kamyab7/MorphNet/internal/protocol/morphweft"
	"github.com/wailsapp/wails/v3/pkg/application"
	"os"
)

// Run starts the native desktop application.
func Run() error {
	if os.Geteuid() == 0 {
		return errors.New("run the desktop as your normal user; install the privileged helper separately")
	}
	registry := &protocol.Registry{}
	// Register additional custom protocol factories here as well as on the server.
	if err := registry.Register(morphweft.Factory{}); err != nil {
		return err
	}
	service := NewService(registry)
	app := application.New(application.Options{
		Name:        "MorphNet",
		Description: "MorphNet control client",
		Icon:        appIcon,
		Linux:       application.LinuxOptions{ApplicationID: "com.morphnet.desktop", ProgramName: "morphnet"},
		Services:    []application.Service{application.NewService(service)},
		Assets:      application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		Mac:         application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "MorphNet",
		Width: 360, Height: 500, MinWidth: 320, MinHeight: 480,
		BackgroundColour: application.NewRGB(8, 13, 25),
		URL:              "/",
		Linux:            application.LinuxWindow{Icon: appIcon},
	})
	return app.Run()
}
