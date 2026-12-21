package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScheduleNext(t *testing.T) {
	at := func(text string) time.Time {
		moment, err := time.ParseInLocation("2006-01-02 15:04", text, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return moment
	}
	tests := []struct {
		schedule schedule
		after    string
		want     string
	}{
		{schedule{Every: "day", Hour: 3}, "2026-12-20 02:00", "2026-12-20 03:00"},
		{schedule{Every: "day", Hour: 3}, "2026-12-20 03:00", "2026-12-21 03:00"},
		{schedule{Every: "day", Hour: 3}, "2026-12-31 22:00", "2027-01-01 03:00"},
		{schedule{Every: "week", Weekday: 1, Hour: 2}, "2026-12-20 10:00", "2026-12-21 02:00"}, // a Sunday
		{schedule{Every: "week", Weekday: 0, Hour: 2}, "2026-12-20 10:00", "2026-12-27 02:00"},
	}
	for _, test := range tests {
		if got := test.schedule.next(at(test.after)); !got.Equal(at(test.want)) {
			t.Errorf("%+v after %s = %s, want %s", test.schedule, test.after, got, test.want)
		}
	}
	if got := (schedule{}).next(time.Now()); !got.IsZero() {
		t.Errorf("no schedule gives %s", got)
	}
}

func TestScheduledScan(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("photo/b.jpg", "same")
	handler := nas.handler()
	expectStatus(t, send(t, handler, "PUT", "/api/folders", `["`+nas.path("photo")+`"]`), 200)
	expectStatus(t, send(t, handler, "PUT", "/api/automation", `{"schedule":{"every":"month"}}`), 400)
	response := send(t, handler, "PUT", "/api/automation", `{"schedule":{"every":"day","hour":4},"notify":true}`)
	expectStatus(t, response, 200)
	if !strings.Contains(response.Body.String(), `"nextScan"`) {
		t.Errorf("no next scan: %s", response.Body)
	}
	settings, err := nas.automation()
	if err != nil {
		t.Fatal(err)
	}
	var saved time.Time
	if err := nas.store.setting("last_scheduled_scan", &saved); err != nil {
		t.Fatal(err)
	}
	due := settings.Schedule.next(saved)
	if err := nas.startScheduledScan(due.Add(-time.Minute)); err != nil || nas.scanner.done != nil {
		t.Fatalf("started too early: %v", err)
	}
	if err := nas.startScheduledScan(due); err != nil {
		t.Fatal(err)
	}
	<-nas.scanner.done
	if got := strings.Join(nas.groupNames(), " "); got != "photo/a.jpg photo/b.jpg" {
		t.Errorf("groups = %s", got)
	}
	// Once is enough.
	done := nas.scanner.done
	if err := nas.startScheduledScan(due.Add(time.Minute)); err != nil || nas.scanner.done != done {
		t.Errorf("started again: %v", err)
	}
}

func TestNotify(t *testing.T) {
	nas := newTestNAS(t)
	folder := t.TempDir()
	calls := filepath.Join(folder, "calls")
	script := filepath.Join(folder, "synodsmnotify")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"$@\" >> "+calls+"\n[ \"$5\" != TidyNAS:notify:scan_failed ] || { echo refused; exit 3; }\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	original := dsmNotify
	dsmNotify = script
	t.Cleanup(func() { dsmNotify = original })

	nas.notify(notifyScanDone, time.Minute) // too short to be worth it
	nas.notify(notifyScanDone, time.Hour)
	if err := nas.store.setSetting("automation", automation{Notify: false}); err != nil {
		t.Fatal(err)
	}
	nas.notify(notifyAnalysisDone, time.Hour)
	data, _ := os.ReadFile(calls)
	if got := strings.TrimSpace(string(data)); got != "-c SYNO.SDS.TidyNAS.Application @administrators TidyNAS:notify:title TidyNAS:notify:scan_done" {
		t.Errorf("calls = %q", got)
	}
	if problem := nas.notifyProblem(); problem != "" {
		t.Errorf("problem = %q", problem)
	}
	if err := nas.store.setSetting("automation", automation{Notify: true}); err != nil {
		t.Fatal(err)
	}
	nas.notify(notifyScanFailed, time.Hour)
	if problem := nas.notifyProblem(); !strings.Contains(problem, "refused") {
		t.Errorf("problem = %q", problem)
	}
}
