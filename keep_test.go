package main

import (
	"testing"
	"time"
)

func TestSortByKeep(t *testing.T) {
	now := time.Now()
	tests := []struct {
		keep, other, reason string
	}{
		{"/volume1/photo/2019/Urlaub Kroatien/IMG_1.jpg", "/volume1/photo/IMG_1.jpg", "most specific folder"},
		{"/volume1/photo/2019/Urlaub Kroatien/IMG_1.jpg", "/volume1/photo/2019/IMG_1.jpg", "most specific folder"},
		{"/volume1/photo/2019/Urlaub Kroatien/IMG_1.jpg", "/volume1/photo/2019/Urlaub/IMG_1.jpg", "most specific folder"},
		{"/volume1/photo/2019/IMG_1.jpg", "/volume1/photo/IMG_1.jpg", "most specific folder"},
		{"/volume1/photo/Kroatien/IMG_1 (1).jpg", "/volume1/photo/DCIM/100APPLE/IMG_1.jpg", "already sorted into a folder"},
		{"/volume1/photo/Kroatien/IMG_1.jpg", "/volume1/homes/anna/Photos/MobileBackup/iPhone von Anna/IMG_1.jpg", "already sorted into a folder"},
		{"/volume1/photo/2019/Kroatien/IMG_1.jpg", "/volume1/backup/alter PC/photo/2019/Kroatien/IMG_1.jpg", "already sorted into a folder"},
		{"/volume1/photo/Kroatien/IMG_1.jpg", "/volume1/photo/Kroatien/IMG_1 (1).jpg", "not named like a copy"},
		{"/volume1/photo/Kroatien/b.jpg", "/volume1/photo/Kroatien/a.jpg", "oldest file"},
		{"/volume1/photo/Altstadt Wien/a.jpg", "/volume1/photo/neu/a.jpg", "already sorted into a folder"},
		{"/volume1/photo/Neu-Ulm Ausflug/a.jpg", "/volume1/photo/Wien/a.jpg", "most specific folder"},
	}
	for _, test := range tests {
		files := []groupFile{
			{fileRef: fileRef{Path: test.other}, Modified: now},
			{fileRef: fileRef{Path: test.keep}, Modified: now.Add(-time.Hour)},
		}
		if reason := sortByKeep(files); files[0].Path != test.keep || reason != test.reason {
			t.Errorf("keep %s (%s), want %s (%s)", files[0].Path, reason, test.keep, test.reason)
		}
	}
}
