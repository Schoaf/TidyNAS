package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// The texts of the notifications are in ui/texts/enu/strings, because DSM only shows texts that it knows.
const (
	notifyScanDone     = "scan_done"
	notifyScanFailed   = "scan_failed"
	notifyAnalysisDone = "analysis_done"
)

// minNotifyWork is how long a scan or analysis has to take to be worth a notification.
const minNotifyWork = 5 * time.Minute

var (
	dsmNotify = "/usr/syno/bin/synodsmnotify"

	notifyMutex   sync.Mutex
	lastNotifyErr string
)

// notify shows a message to the administrators in DSM, if they want that and the work took long enough.
func (a *app) notify(message string, worked time.Duration) {
	settings, err := a.automation()
	if err != nil || !settings.Notify || worked < minNotifyWork {
		return
	}
	if _, err := os.Stat(dsmNotify); err != nil {
		return // not on a NAS
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, dsmNotify, "-c", "SYNO.SDS.TidyNAS.Application", "@administrators",
		"TidyNAS:notify:title", "TidyNAS:notify:"+message).CombinedOutput()
	problem := ""
	if err != nil {
		problem = strings.TrimSpace(err.Error() + ": " + string(output))
	}
	notifyMutex.Lock()
	lastNotifyErr = problem
	notifyMutex.Unlock()
}

func (a *app) notifyProblem() string {
	notifyMutex.Lock()
	defer notifyMutex.Unlock()
	return lastNotifyErr
}
