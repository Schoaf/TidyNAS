package main

import (
	"context"
	"log"
	"net/http"
	"time"
)

// schedule says when TidyNAS scans by itself, in the time of the NAS.
type schedule struct {
	Every   string `json:"every"`   // "", day or week
	Weekday int    `json:"weekday"` // 0 is Sunday
	Hour    int    `json:"hour"`
}

// next returns the first time of the schedule after a moment, or zero when there is none.
func (s schedule) next(after time.Time) time.Time {
	if s.Every != "day" && s.Every != "week" {
		return time.Time{}
	}
	day := time.Date(after.Year(), after.Month(), after.Day(), s.Hour, 0, 0, 0, after.Location())
	for !day.After(after) || (s.Every == "week" && int(day.Weekday()) != s.Weekday) {
		day = time.Date(day.Year(), day.Month(), day.Day()+1, s.Hour, 0, 0, 0, day.Location())
	}
	return day
}

// automation is what TidyNAS does without being asked.
type automation struct {
	Schedule schedule `json:"schedule"`
	// Notify administrators in DSM when a long scan or analysis has finished.
	Notify bool `json:"notify"`
}

const checkScheduleEvery = time.Minute

func (a *app) automation() (automation, error) {
	settings := automation{Schedule: schedule{Hour: 3}, Notify: true} // at night
	return settings, a.store.setting("automation", &settings)
}

// runSchedule starts the scans of the schedule until the context ends. A scan that was due while the NAS was off starts
// as soon as it runs again. A paused scan continues.
func (a *app) runSchedule(ctx context.Context) {
	ticker := time.NewTicker(checkScheduleEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := a.startScheduledScan(now); err != nil {
				log.Printf("scheduled scan: %v", err)
			}
		}
	}
}

func (a *app) startScheduledScan(now time.Time) error {
	settings, err := a.automation()
	if err != nil {
		return err
	}
	var last time.Time
	if err := a.store.setting("last_scheduled_scan", &last); err != nil {
		return err
	}
	due := settings.Schedule.next(last)
	if due.IsZero() || due.After(now) {
		return nil
	}
	// While files are cleaned up, try again in a minute. A running scan does the work already.
	if a.cleaner.status().Pending > 0 {
		return nil
	}
	if !a.scanner.current().IsRunning {
		if err := a.startScan(false); err != nil {
			return err
		}
	}
	return a.store.setSetting("last_scheduled_scan", now)
}

type automationAnswer struct {
	automation
	NextScan time.Time `json:"nextScan,omitzero"`
	// Why DSM did not show the last notification.
	NotifyProblem string `json:"notifyProblem,omitempty"`
}

func (a *app) showAutomation(*http.Request) (any, error) {
	settings, err := a.automation()
	if err != nil {
		return nil, err
	}
	var last time.Time
	if err := a.store.setting("last_scheduled_scan", &last); err != nil {
		return nil, err
	}
	return automationAnswer{settings, settings.Schedule.next(last), a.notifyProblem()}, nil
}

func (a *app) saveAutomation(r *http.Request) (any, error) {
	var settings automation
	if err := readJSON(r, &settings); err != nil {
		return nil, err
	}
	plan := settings.Schedule
	if (plan.Every != "" && plan.Every != "day" && plan.Every != "week") || plan.Hour < 0 || plan.Hour > 23 || plan.Weekday < 0 || plan.Weekday > 6 {
		return nil, badRequest("This schedule is not possible.")
	}
	// The schedule counts from now, so a change does not start a scan right away.
	if err := a.store.setSetting("last_scheduled_scan", time.Now()); err != nil {
		return nil, err
	}
	if err := a.store.setSetting("automation", settings); err != nil {
		return nil, err
	}
	return a.showAutomation(r)
}
