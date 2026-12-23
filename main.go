package main

import (
	"database/sql"
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed web/*
var webFiles embed.FS

const targetMinutes = 9 * 60

var (
	datePattern  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	monthPattern = regexp.MustCompile(`^\d{4}-\d{2}$`)
)

type entry struct {
	Date        string `json:"date"`
	DayType     string `json:"day_type"`
	ClockIn     string `json:"clock_in"`
	ClockOut    string `json:"clock_out"`
	BreakMinutes int   `json:"break_minutes"`
}

type dayView struct {
	Date            string `json:"date"`
	Weekday         string `json:"weekday"`
	DayType         string `json:"day_type"`
	ClockIn         string `json:"clock_in"`
	ClockOut        string `json:"clock_out"`
	BreakMinutes    int    `json:"break_minutes"`
	WorkedMinutes   int    `json:"worked_minutes"`
	ExpectedMinutes int    `json:"expected_minutes"`
	BalanceMinutes  int    `json:"balance_minutes"`
	IsToday         bool   `json:"is_today"`
	IsFuture        bool   `json:"is_future"`
}

type monthResponse struct {
	Month                 string    `json:"month"`
	Today                 string    `json:"today"`
	Days                  []dayView `json:"days"`
	ExpectedMinutes       int       `json:"expected_minutes"`
	ActualMinutes         int       `json:"actual_minutes"`
	BalanceMinutes        int       `json:"balance_minutes"`
	AverageMinutes        int       `json:"average_minutes"`
	EligibleDays          int       `json:"eligible_days"`
	RemainingWorkingDays  int       `json:"remaining_working_days"`
	RequiredDailyMinutes  int       `json:"required_daily_minutes"`
}

func main() {
	dataDir := os.Getenv("TIMESHEET_DATA_DIR")
	if dataDir == "" {
		dataDir = "data"
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		log.Fatal(err)
	}

	db, err := sql.Open("sqlite", filepath.Join(dataDir, "timesheet.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode = WAL; PRAGMA busy_timeout = 5000;`); err != nil {
		log.Fatal(err)
	}
	if err := initDB(db); err != nil {
		log.Fatal(err)
	}

	webRoot, err := fs.Sub(webFiles, "web")
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/month", monthHandler(db))
	mux.HandleFunc("GET /api/month/export", exportMonthHandler(db))
	mux.HandleFunc("POST /api/entry", saveEntryHandler(db))
	mux.HandleFunc("DELETE /api/entry", deleteEntryHandler(db))
	mux.Handle("/", http.FileServer(http.FS(webRoot)))

	addr := os.Getenv("TIMESHEET_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	log.Printf("Timesheet running at http://%s", addr)
	log.Fatal(http.ListenAndServe(addr, securityHeaders(mux)))
}

func initDB(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS entries (
		date TEXT PRIMARY KEY,
		day_type TEXT NOT NULL DEFAULT 'work' CHECK(day_type IN ('work','week_off','holiday','leave')),
		clock_in TEXT NOT NULL DEFAULT '',
		clock_out TEXT NOT NULL DEFAULT '',
		break_minutes INTEGER NOT NULL DEFAULT 0 CHECK(break_minutes >= 0 AND break_minutes <= 1440)
	)`)
	return err
}

func monthHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		monthText := r.URL.Query().Get("month")
		if !monthPattern.MatchString(monthText) {
			writeError(w, http.StatusBadRequest, "month must use YYYY-MM format")
			return
		}
		monthStart, err := time.ParseInLocation("2006-01", monthText, time.Local)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid month")
			return
		}
		today := time.Now().In(time.Local)
		todayDate := today.Format("2006-01-02")
		monthEnd := monthStart.AddDate(0, 1, 0)

		rows, err := db.Query(`SELECT date, day_type, clock_in, clock_out, break_minutes FROM entries WHERE date >= ? AND date < ? ORDER BY date`, monthStart.Format("2006-01-02"), monthEnd.Format("2006-01-02"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not load entries")
			return
		}
		stored := make(map[string]entry)
		for rows.Next() {
			var item entry
			if err := rows.Scan(&item.Date, &item.DayType, &item.ClockIn, &item.ClockOut, &item.BreakMinutes); err != nil {
				rows.Close()
				writeError(w, http.StatusInternalServerError, "could not read entries")
				return
			}
			stored[item.Date] = item
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, "could not read entries")
			return
		}
		rows.Close()

		result := monthResponse{Month: monthText, Today: todayDate, Days: make([]dayView, 0, monthEnd.Day())}
		for day := monthStart; day.Before(monthEnd); day = day.AddDate(0, 0, 1) {
			dateText := day.Format("2006-01-02")
			item, exists := stored[dateText]
			if !exists {
				item = entry{Date: dateText, DayType: defaultDayType(day)}
			}
			if item.DayType == "" {
				item.DayType = defaultDayType(day)
			}
			worked := 0
			if item.DayType == "work" {
				worked = calculateWorked(item.ClockIn, item.ClockOut, item.BreakMinutes)
			}
			isToday := dateText == todayDate
			isFuture := dateText > todayDate
			expected := 0
			if item.DayType == "work" && !isFuture {
				expected = targetMinutes
				result.ExpectedMinutes += targetMinutes
				result.ActualMinutes += worked
				result.EligibleDays++
			}
			if item.DayType == "work" && isFuture {
				result.RemainingWorkingDays++
			}
			result.Days = append(result.Days, dayView{
				Date: dateText, Weekday: day.Weekday().String(), DayType: item.DayType,
				ClockIn: item.ClockIn, ClockOut: item.ClockOut, BreakMinutes: item.BreakMinutes,
				WorkedMinutes: worked, ExpectedMinutes: expected, BalanceMinutes: worked - expected,
				IsToday: isToday, IsFuture: isFuture,
			})
		}
		result.BalanceMinutes = result.ActualMinutes - result.ExpectedMinutes
		if result.EligibleDays > 0 {
			result.AverageMinutes = result.ActualMinutes / result.EligibleDays
		}
		if result.RemainingWorkingDays > 0 && result.BalanceMinutes < 0 {
			result.RequiredDailyMinutes = targetMinutes + (-result.BalanceMinutes+result.RemainingWorkingDays-1)/result.RemainingWorkingDays
		}
		writeJSON(w, http.StatusOK, result)
	}
}

func saveEntryHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var item entry
		if err := decoder.Decode(&item); err != nil {
			writeError(w, http.StatusBadRequest, "invalid entry payload")
			return
		}
		if !datePattern.MatchString(item.Date) {
			writeError(w, http.StatusBadRequest, "date must use YYYY-MM-DD format")
			return
		}
		parsedDate, err := time.ParseInLocation("2006-01-02", item.Date, time.Local)
		if err != nil || parsedDate.Format("2006-01-02") != item.Date {
			writeError(w, http.StatusBadRequest, "invalid date")
			return
		}
		if !validDayType(item.DayType) {
			writeError(w, http.StatusBadRequest, "invalid day type")
			return
		}
		if item.DayType != "work" {
			item.ClockIn = ""
			item.ClockOut = ""
			item.BreakMinutes = 0
		}
		if item.BreakMinutes < 0 || item.BreakMinutes > 1440 {
			writeError(w, http.StatusBadRequest, "break minutes must be between 0 and 1440")
			return
		}
		if !validClock(item.ClockIn) || !validClock(item.ClockOut) {
			writeError(w, http.StatusBadRequest, "times must use 24-hour HH:MM format")
			return
		}
		if (item.ClockIn == "") != (item.ClockOut == "") {
			writeError(w, http.StatusBadRequest, "enter both in and out times")
			return
		}
		if item.ClockIn != "" && calculateWorked(item.ClockIn, item.ClockOut, item.BreakMinutes) < 0 {
			writeError(w, http.StatusBadRequest, "break cannot exceed the time between in and out")
			return
		}
		_, err = db.Exec(`INSERT INTO entries(date, day_type, clock_in, clock_out, break_minutes) VALUES(?,?,?,?,?)
			ON CONFLICT(date) DO UPDATE SET day_type=excluded.day_type, clock_in=excluded.clock_in, clock_out=excluded.clock_out, break_minutes=excluded.break_minutes`,
			item.Date, item.DayType, item.ClockIn, item.ClockOut, item.BreakMinutes)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not save entry")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
	}
}

func deleteEntryHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		dateText := r.URL.Query().Get("date")
		if !datePattern.MatchString(dateText) {
			writeError(w, http.StatusBadRequest, "date must use YYYY-MM-DD format")
			return
		}
		if _, err := time.Parse("2006-01-02", dateText); err != nil {
			writeError(w, http.StatusBadRequest, "invalid date")
			return
		}
		if _, err := db.Exec("DELETE FROM entries WHERE date = ?", dateText); err != nil {
			writeError(w, http.StatusInternalServerError, "could not reset entry")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "reset"})
	}
}

func defaultDayType(day time.Time) string {
	if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
		return "week_off"
	}
	return "work"
}

func validDayType(value string) bool {
	switch value {
	case "work", "week_off", "holiday", "leave":
		return true
	default:
		return false
	}
}

func validClock(value string) bool {
	if value == "" {
		return true
	}
	parsed, err := time.Parse("15:04", value)
	return err == nil && parsed.Format("15:04") == value
}

func calculateWorked(clockIn, clockOut string, breakMinutes int) int {
	if clockIn == "" || clockOut == "" {
		return 0
	}
	in, errIn := time.Parse("15:04", clockIn)
	out, errOut := time.Parse("15:04", clockOut)
	if errIn != nil || errOut != nil {
		return 0
	}
	minutes := out.Hour()*60 + out.Minute() - (in.Hour()*60 + in.Minute())
	if minutes < 0 {
		minutes += 24 * 60
	}
	minutes -= breakMinutes
	if minutes < 0 {
		return -1
	}
	return minutes
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

