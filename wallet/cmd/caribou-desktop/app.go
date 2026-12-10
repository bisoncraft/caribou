//go:build cgo

package main

// Full screen cgo solution. Seems to work on Debian.
// TODO: Check multi-screen.
// https://github.com/webview/webview/issues/458#issuecomment-738034846

/*
#cgo darwin LDFLAGS: -framework CoreGraphics
#cgo linux pkg-config: x11
#if defined(__APPLE__)
#include <CoreGraphics/CGDisplayConfiguration.h>
int display_width() {
	return CGDisplayPixelsWide(CGMainDisplayID());
}
int display_height() {
	return CGDisplayPixelsHigh(CGMainDisplayID());
}
#elif defined(_WIN32)
#include <wtypes.h>
int display_width() {
	RECT desktop;
	const HWND hDesktop = GetDesktopWindow();
	GetWindowRect(hDesktop, &desktop);
	return desktop.right;
}
int display_height() {
	RECT desktop;
	const HWND hDesktop = GetDesktopWindow();
	GetWindowRect(hDesktop, &desktop);
	return desktop.bottom;
}
#else
#include <X11/Xlib.h>
int display_width() {
	Display* d = XOpenDisplay(NULL);
	Screen*  s = DefaultScreenOfDisplay(d);
	return s->width;
}
int display_height() {
	Display* d = XOpenDisplay(NULL);
	Screen*  s = DefaultScreenOfDisplay(d);
	return s->height;
}
#endif
*/
import "C"
import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"fyne.io/systray"
	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/wallet/app"
	"github.com/bisoncraft/caribou/wallet/appserver"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/core"
	webview "github.com/bisoncraft/webview_go"
	"github.com/gen2brain/beeep"
	"github.com/pkg/browser"
)

func mainCore() error {
	appCtx, cancel := context.WithCancel(context.Background())
	defer cancel() // don't leak on the earliest returns

	// Parse configuration.
	cfg, err := configure()
	if err != nil {
		return fmt.Errorf("configuration error: %w", err)
	}

	// Filter registered assets.
	asset.SetNetwork(cfg.Net)

	// A single process cannot run multiple webview windows, so we run webview
	// as a subprocess. We could create a simpler webview binary to call that
	// would be substantially smaller than the caribou binary, but when done that
	// way, the opened window does not have the icon that the system associates
	// with caribou and taskbar icons won't be stacked. Instead, we'll create a
	// short path here and execute ourself with the --webview flag.
	if cfg.Webview != "" {
		url := cfg.Webview
		if url == "-" {
			// The URL carries the capability token, so the parent passes it
			// on stdin, not in argv where other users can read it.
			line, err := bufio.NewReader(os.Stdin).ReadString('\n')
			if err != nil && line == "" {
				return fmt.Errorf("reading the webview URL from stdin: %w", err)
			}
			url = strings.TrimSpace(line)
		}
		runWebview(url, uintptr(cfg.WebviewMonitor), cfg.Devtools)
		return nil
	}

	// Prepare the image file for desktop notifications.
	if tmpLogoPath := storeTmpLogo(); tmpLogoPath != "" {
		defer os.RemoveAll(tmpLogoPath)
	}

	// Initialize logging.
	utc := !cfg.LocalLogs
	logMaker, closeLogger := app.InitLogging(cfg.LogPath, cfg.DebugLevel, cfg.LogStdout, utc)
	defer closeLogger()
	log = logMaker.Logger("APP")
	log.Infof("%s version %s (Go version %s)", appName, app.Version, runtime.Version())
	if utc {
		log.Infof("Logging with UTC time stamps. Current local time is %v",
			time.Now().Local().Format("15:04:05 MST"))
	}

	syncDir := cfg.NetDir()

	// The --kill flag is a backup measure to end a background process (that
	// presumably is still busy).
	if cfg.Kill {
		sendKillSignal(syncDir)
		return nil
	}

	// The first window opens on the monitor this instance was launched from.
	// A second instance passes its own to the running one instead.
	launchMon := launchMonitor()

	startServer, err := synchronize(syncDir, launchMon)
	if err != nil || !startServer {
		// If we didn't start the server but there is no error, and it means
		// that we've successfully sent an open window request to an already
		// running instance.
		return err
	}

	if cfg.CPUProfile != "" {
		f, err := os.Create(cfg.CPUProfile)
		if err != nil {
			return fmt.Errorf("error starting CPU profiler: %w", err)
		}
		err = pprof.StartCPUProfile(f)
		if err != nil {
			return fmt.Errorf("error starting CPU profiler: %w", err)
		}
		defer pprof.StopCPUProfile()
	}

	defer func() {
		if pv := recover(); pv != nil {
			log.Criticalf("Uh-oh! \n\nPanic:\n\n%v\n\nStack:\n\n%v\n\n",
				pv, string(debug.Stack()))
		}
	}()

	// Prepare the Core.
	clientCore, err := core.New(cfg.Core(logMaker.Logger("CORE")))
	if err != nil {
		return fmt.Errorf("error creating client core: %w", err)
	}

	// Handle shutdown by user (if running via terminal), or on system shutdown.
	// TODO: SIGTERM is apparently spoofed by Go for Windows. Nice feature, but
	// not well documented. Test to verify. Could also catch SIGKILL, which is
	// sent after a configured timeout if the program doesn't exit on SIGTERM.
	killChan := make(chan os.Signal, 1)
	signal.Notify(killChan, os.Interrupt /* ctrl-c */, syscall.SIGTERM /* system shutdown */)
	go func() {
		for range killChan {
			log.Infof("Shutting down...")
			cancel()
			return
		}
	}()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		clientCore.Run(appCtx)
		cancel() // in the event that Run returns prematurely prior to context cancellation
	}()

	<-clientCore.Ready()

	defer func() {
		log.Info("Exiting caribou main.")
		cancel()  // no-op with clean rpc/web server setup
		wg.Wait() // no-op with clean setup and shutdown
	}()

	webCfg := cfg.Web(clientCore, logMaker.Logger("WEB"), utc)
	// This shell opens every window itself, so only its windows need to
	// reach the server, and nobody needs the banner's URL.
	webCfg.CapabilityGate = true
	webCfg.NoBrowserBanner = true
	webSrv, err := appserver.New(webCfg)
	if err != nil {
		return fmt.Errorf("failed creating web server: %w", err)
	}

	webStart := make(chan error)
	wg.Add(1)
	go func() {
		defer wg.Done()
		cm := util.NewConnectionMaster(webSrv)
		webStart <- cm.Connect(appCtx)
		cm.Wait()
	}()

	if err := <-webStart; err != nil {
		return err
	}

	// No errors running webserver, so we can be certain we won any race between
	// starting instances. Start the sync server now.
	// Window-open requests carry the monitor to open on (0 for the default).
	// No buffer: senders drop a request the window loop is not ready for.
	openC := make(chan uintptr)
	// devtoolsC carries the tray's requests for a window with the developer
	// tools, the same way.
	devtoolsC := make(chan uintptr)
	wg.Add(1)
	go func() {
		defer wg.Done()
		runServer(appCtx, syncDir, openC, killChan, cfg.Net)
	}()

	openWindow := func(monitor uintptr, devtools bool) {
		if devtools {
			log.Warnf("Opening a window with the developer tools. Anyone at this machine can use them to run script in the unlocked app.")
		}
		wg.Add(1)
		go func() {
			runWebviewSubprocess(appCtx, webSrv.BootstrapURL(), monitor, devtools)
			wg.Done()
		}()
	}

	openWindow(launchMon, cfg.Devtools)

	wg.Add(1)
	go func() {
		defer func() {
			systray.SetTooltip("Shutting down. Please wait...")
			systray.Quit()
			wg.Done()
			defer cancel()
		}()
	windowloop:
		for {
			select {
			case <-windowManager.zeroLeft:
				if windowManager.persist.Load() {
					continue // ignore
				}
				if err := clientCore.Logout(); err != nil {
					log.Errorf("Core logout error: %v", err)
				}
				break windowloop
			case <-appCtx.Done():
				break windowloop
			case monitor := <-openC:
				openWindow(monitor, cfg.Devtools)
			case monitor := <-devtoolsC:
				openWindow(monitor, true)
			}
		}
	}()

	activeState := make(chan bool, 8)
	wg.Add(1)
	go func() {
		defer wg.Done()
		active := true // starting with "Force Quit"
		for {
			select {
			case <-time.After(time.Second):
				// inelegant polling? Even Core doesn't know until it checks, so
				// can't feasibly rig a signal from Core without changes there.
				coreActive := clientCore.Active()
				if coreActive != active {
					active = coreActive
					activeState <- coreActive
				}
			case <-appCtx.Done():
				return
			}
		}
	}()

	systray.Run(func() {
		systrayOnReady(appCtx, filepath.Dir(cfg.LogPath), openC, devtoolsC, killChan, activeState)
	}, nil)

	closeAllWindows()

	log.Infof("Shutting down...")
	cancel()
	wg.Wait()

	return nil
}

var windowManager = &struct {
	sync.Mutex
	counter  uint32
	windows  map[uint32]*exec.Cmd
	zeroLeft chan struct{}
	persist  atomic.Bool
}{
	windows:  make(map[uint32]*exec.Cmd),
	zeroLeft: make(chan struct{}, 1),
}

func closeWindow(windowID uint32) {
	m := windowManager
	m.Lock()
	cmd, found := m.windows[windowID]
	if !found {
		m.Unlock()
		// Probably killed by caller via closeAllWindows.
		return
	}
	delete(m.windows, windowID)
	remain := len(m.windows)
	m.Unlock()
	if remain == 0 {
		select {
		case m.zeroLeft <- struct{}{}:
		default:
		}
	}
	log.Infof("Closing window. %d windows remain open.", remain)
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		log.Errorf("Failed to kill %v: %v", cmd, err)
	}
}

func closeAllWindows() {
	m := windowManager
	m.Lock()
	defer m.Unlock()
	for windowID, cmd := range m.windows {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			log.Errorf("Failed to kill %v: %v", cmd, err)
		}
		delete(m.windows, windowID)
	}
}

// bindJSFunctions exports functions callable in the frontend
func bindJSFunctions(w webview.WebView) {
	w.Bind("isWebview", func() bool {
		return true
	})

	w.Bind("openUrl", func(rawURL string) {
		u, err := externalURL(rawURL)
		if err != nil {
			log.Errorf("Not opening a link: %v", err)
			return
		}
		switch runtime.GOOS {
		case "linux":
			err = exec.Command("xdg-open", u).Start()
		case "windows":
			err = exec.Command("rundll32", "url.dll", "FileProtocolHandler", u).Start()
		}
		if err != nil {
			log.Errorf("unable to run URL handler: %s", err.Error())
		}
	})

	w.Bind("sendOSNotification", func(title, body string) {
		sendDesktopNotification(title, body)
	})
}

func runWebview(url string, monitor uintptr, devtools bool) {
	// The developer tools are off unless asked for: they let anyone at the
	// machine run script in the unlocked app.
	w := webview.New(devtools)
	defer w.Destroy()
	installEditMenu()
	w.SetTitle(appTitle)
	w.SetSize(600, 600, webview.HintMin)
	if runtime.GOOS == "windows" { // windows can use icons in its resources section, or ico files
		useIcon(w, "#32512") // IDI_APPLICATION, see winres.json and https://learn.microsoft.com/en-us/windows/win32/menurc/about-icons
	} else {
		useIconBytes(w, Icon) // useIcon(w, "src/dexc.png")
	}

	if !placeWindow(w, monitor) {
		width, height := limitedWindowWidthAndHeight(float64(C.display_width()), float64(C.display_height()))
		w.SetSize(int(width), int(height), webview.HintNone)
	}
	w.Init(navigationGuard)
	bindJSFunctions(w)
	w.Navigate(url)
	w.Run()
}

func runWebviewSubprocess(ctx context.Context, url string, monitor uintptr, devtools bool) {
	// "-" reads the URL from stdin. It carries the capability token, which
	// must not go in argv.
	args := []string{"--webview", "-"}
	if monitor != 0 {
		args = append(args, "--webview-monitor", strconv.FormatUint(uint64(monitor), 10))
	}
	// The child reads the config file too, but not this process's command
	// line, so a --devtools given there is passed on.
	if devtools {
		args = append(args, "--devtools")
	}
	cmd := exec.CommandContext(ctx, exePath, args...)
	cmd.Stdin = strings.NewReader(url + "\n")
	if err := cmd.Start(); err != nil {
		log.Errorf("webview start error: %v", err)
		return
	}
	m := windowManager
	m.Lock()
	m.counter++
	windowID := windowManager.counter
	m.windows[windowID] = cmd
	windowCount := len(m.windows)
	m.Unlock()
	defer closeWindow(windowID)
	log.Infof("Opening new window. %d windows open now", windowCount)
	if err := cmd.Wait(); err != nil {
		log.Errorf("webview error: %v", err)
	}
}

func systrayOnReady(ctx context.Context, logDirectory string, openC, devtoolsC chan<- uintptr,
	killC chan<- os.Signal, activeState <-chan bool) {
	systray.SetIcon(FavIcon)
	systray.SetTitle("Caribou")
	systray.SetTooltip("Self-custodial multi-wallet")

	// TODO: Consider reworking main so we can show the icon earlier?
	// mStarting := systray.AddMenuItem("Starting...", "Starting up. Please wait...")
	// var addr string
	// var ok bool
	// select {
	// case addr, ok = <-appserverReady:
	// 	if !ok { // no webserver started
	// 		fmt.Fprintln(os.Stderr, "Web server required!")
	// 		cancel()
	// 		return
	// 	}
	// case <-mainDone:
	// 	return
	// }

	// mStarting.Hide()

	mOpen := systray.AddMenuItem("Open", "Open Caribou window")
	mOpen.SetIcon(FavIcon)
	go func() {
		for range mOpen.ClickedCh {
			select {
			case openC <- cursorMonitor(): // the monitor whose tray was clicked
				log.Debug("Received window reopen request from system tray")
			default:
				log.Infof("Ignored a window open request from the system tray")
			}
		}
	}()

	systray.AddSeparator()

	if logDirURL, err := app.FilePathToURL(logDirectory); err != nil {
		log.Errorf("error constructing log directory URL: %v", err)
	} else {
		mLogs := systray.AddMenuItem("Open logs folder", "Open the folder with your wallet logs.")
		go func() {
			for range mLogs.ClickedCh {
				if err := browser.OpenURL(logDirURL); err != nil {
					fmt.Fprintln(os.Stderr, err) // you're actually looking for the log file, so info on stdout is warranted
					log.Errorf("Unable to open log file directory: %v", err)
				}
			}
		}()
	}

	// For troubleshooting with a user, who can't easily start the app with
	// --devtools. It opens a new window, as the developer tools can only be
	// turned on when a window is made, and nothing is saved: the next window
	// opened with Open has them off again, unless the app was started with
	// --devtools.
	mDevtools := systray.AddMenuItem("Open with developer tools",
		"Open a Caribou window with the developer tools, for troubleshooting.")
	go func() {
		for range mDevtools.ClickedCh {
			select {
			case devtoolsC <- cursorMonitor():
				log.Debug("Received a developer tools window request from system tray")
			default:
				log.Infof("Ignored a developer tools window request from the system tray")
			}
		}
	}()

	systray.AddSeparator()

	mPersist := systray.AddMenuItemCheckbox("Persist after windows closed.",
		"Keep the process running after all windows are closed. "+
			"Shutdown is initiated through the Quit item in the system tray menu.", false)
	go func() {
		for range mPersist.ClickedCh {
			var persisting = !mPersist.Checked() // toggle
			if persisting {
				mPersist.Check()
			} else {
				mPersist.Uncheck()
			}
			windowManager.persist.Store(persisting)
		}
	}()

	mQuit := systray.AddMenuItem("Quit", "Shut down Caribou.")
	go func() {
		for {
			select {
			case active := <-activeState:
				if active {
					mQuit.SetTitle("Force Quit")
					mQuit.SetTooltip("Force Caribou to close.")
				} else {
					mQuit.SetTitle("Quit")
					mQuit.SetTooltip("Shut down Caribou.")
				}
			case <-mQuit.ClickedCh:
				mOpen.Disable()
				mQuit.Disable()
				killC <- os.Interrupt
				return
			}
		}
	}()
}

func sendDesktopNotification(title, msg string) {
	err := beeep.Notify(title, msg, tmpLogoPath)
	if err != nil {
		log.Errorf("error sending desktop notification: %v", err)
		return
	}
}
