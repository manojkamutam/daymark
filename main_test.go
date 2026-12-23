package main

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDefaultDayType(t *testing.T) {
	tests := []struct {
		date string
		want string
	}{
		{"2026-09-28", "work"}, // Monday
		{"2026-09-26", "week_off"},
		{"2026-09-27", "week_off"},
	}
	for _, test := range tests {
		day, err := time.Parse("2006-01-02", test.date)
		if err != nil {
			t.Fatal(err)
		}
		if got := defaultDayType(day); got != test.want {
			t.Errorf("defaultDayType(%s) = %q, want %q", test.date, got, test.want)
		}
	}
}

func TestCalculateWorked(t *testing.T) {
	tests := []struct {
		name, in, out string
		breakMinutes int
		want         int
	}{
		{"normal workday", "09:00", "18:30", 30, 540},
		{"no break", "08:45", "17:45", 0, 540},
		{"overnight", "22:00", "06:30", 30, 480},
		{"empty", "", "", 0, 0},
		{"break exceeds shift", "09:00", "09:30", 45, -1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := calculateWorked(test.in, test.out, test.breakMinutes); got != test.want {
				t.Errorf("calculateWorked() = %d, want %d", got, test.want)
			}
		})
	}
}

func TestSaveEntryAndMonthSummary(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := initDB(db); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest("POST", "/api/entry", strings.NewReader(`{"date":"2026-01-05","day_type":"work","clock_in":"09:00","clock_out":"18:30","break_minutes":30}`))
	response := httptest.NewRecorder()
	saveEntryHandler(db).ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("save status = %d, body = %s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest("GET", "/api/month?month=2026-01", nil)
	response = httptest.NewRecorder()
	monthHandler(db).ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("month status = %d, body = %s", response.Code, response.Body.String())
	}
	var summary monthResponse
	if err := json.Unmarshal(response.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.ActualMinutes != 540 {
		t.Errorf("actual minutes = %d, want 540", summary.ActualMinutes)
	}
	if summary.ExpectedMinutes != summary.EligibleDays*targetMinutes {
		t.Errorf("expected minutes = %d, eligible days = %d", summary.ExpectedMinutes, summary.EligibleDays)
	}
	if summary.AverageMinutes != summary.ActualMinutes/summary.EligibleDays {
		t.Errorf("average minutes = %d, want actual / eligible days", summary.AverageMinutes)
	}
}

func TestSaveEntryRejectsOneSidedTime(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := initDB(db); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("POST", "/api/entry", strings.NewReader(`{"date":"2026-01-05","day_type":"work","clock_in":"09:00","clock_out":"","break_minutes":0}`))
	response := httptest.NewRecorder()
	saveEntryHandler(db).ServeHTTP(response, request)
	if response.Code != 400 {
		t.Fatalf("status = %d, want 400; body = %s", response.Code, response.Body.String())
	}
}

func TestSavingNonWorkingDayClearsTimes(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := initDB(db); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest("POST", "/api/entry", strings.NewReader(`{"date":"2026-01-05","day_type":"holiday","clock_in":"09:00","clock_out":"18:00","break_minutes":30}`))
	response := httptest.NewRecorder()
	saveEntryHandler(db).ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("save status = %d, body = %s", response.Code, response.Body.String())
	}

	var clockIn, clockOut string
	var breakMinutes int
	if err := db.QueryRow(`SELECT clock_in, clock_out, break_minutes FROM entries WHERE date = ?`, "2026-01-05").Scan(&clockIn, &clockOut, &breakMinutes); err != nil {
		t.Fatal(err)
	}
	if clockIn != "" || clockOut != "" || breakMinutes != 0 {
		t.Errorf("non-working day retained time data: in=%q out=%q break=%d", clockIn, clockOut, breakMinutes)
	}
}

func TestExportMonthReports(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := initDB(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO entries(date, day_type, clock_in, clock_out, break_minutes) VALUES('2026-01-05','work','09:00','18:30',30)`); err != nil {
		t.Fatal(err)
	}

	for _, format := range []string{"xlsx", "pdf"} {
		t.Run(format, func(t *testing.T) {
			request := httptest.NewRequest("GET", "/api/month/export?month=2026-01&format="+format, nil)
			response := httptest.NewRecorder()
			exportMonthHandler(db).ServeHTTP(response, request)
			if response.Code != 200 {
				t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
			}
			if !strings.Contains(response.Header().Get("Content-Disposition"), "timesheet-2026-01."+format) {
				t.Errorf("unexpected download filename: %q", response.Header().Get("Content-Disposition"))
			}
			if format == "xlsx" {
				archive, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
				if err != nil || len(archive.File) == 0 {
					t.Fatalf("invalid Excel archive: %v", err)
				}
			} else if !bytes.HasPrefix(response.Body.Bytes(), []byte("%PDF-1.4")) {
				t.Fatal("response is not a PDF")
			}
		})
	}
}
