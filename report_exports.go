package main

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

type responseCapture struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *responseCapture) Header() http.Header { return r.header }
func (r *responseCapture) WriteHeader(status int) { r.status = status }
func (r *responseCapture) Write(data []byte) (int, error) { return r.body.Write(data) }

func exportMonthHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		format := strings.ToLower(r.URL.Query().Get("format"))
		if format != "xlsx" && format != "pdf" {
			writeError(w, http.StatusBadRequest, "format must be xlsx or pdf")
			return
		}

		capture := &responseCapture{header: make(http.Header)}
		monthHandler(db).ServeHTTP(capture, r)
		if capture.status != http.StatusOK {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(capture.status)
			_, _ = w.Write(capture.body.Bytes())
			return
		}
		var report monthResponse
		if err := json.Unmarshal(capture.body.Bytes(), &report); err != nil {
			writeError(w, http.StatusInternalServerError, "could not prepare report")
			return
		}

		filename := "timesheet-" + report.Month + "." + format
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", filename))
		if format == "xlsx" {
			data, err := makeXLSX(report)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "could not create Excel report")
				return
			}
			w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
			_, _ = w.Write(data)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(makePDF(report))
	}
}

type reportCell struct {
	value   string
	numeric bool
}

func makeXLSX(report monthResponse) ([]byte, error) {
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	rows := [][]reportCell{
		{{value: "Daymark monthly timesheet - " + report.Month}},
		{{value: "Expected hours"}, {value: hoursValue(report.ExpectedMinutes), numeric: true}, {value: "Actual hours"}, {value: hoursValue(report.ActualMinutes), numeric: true}, {value: "Balance hours"}, {value: hoursValue(report.BalanceMinutes), numeric: true}},
		{{value: "Daily average (hours)"}, {value: hoursValue(report.AverageMinutes), numeric: true}, {value: "Working days counted"}, {value: strconv.Itoa(report.EligibleDays), numeric: true}, {value: "Remaining workdays"}, {value: strconv.Itoa(report.RemainingWorkingDays), numeric: true}},
		{},
		{{value: "Date"}, {value: "Weekday"}, {value: "Day type"}, {value: "Clock in"}, {value: "Clock out"}, {value: "Break (min)"}, {value: "Worked (hours)"}, {value: "Expected (hours)"}, {value: "Balance (hours)"}},
	}
	for _, day := range report.Days {
		rows = append(rows, []reportCell{
			{value: day.Date}, {value: day.Weekday}, {value: dayTypeLabel(day.DayType)}, {value: day.ClockIn}, {value: day.ClockOut},
			{value: strconv.Itoa(day.BreakMinutes), numeric: true}, {value: hoursValue(day.WorkedMinutes), numeric: true},
			{value: hoursValue(day.ExpectedMinutes), numeric: true}, {value: hoursValue(day.BalanceMinutes), numeric: true},
		})
	}

	var sheet strings.Builder
	sheet.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for rowIndex, row := range rows {
		fmt.Fprintf(&sheet, `<row r="%d">`, rowIndex+1)
		for columnIndex, cell := range row {
			if cell.numeric {
				fmt.Fprintf(&sheet, `<c r="%s%d"><v>%s</v></c>`, excelColumn(columnIndex+1), rowIndex+1, xmlText(cell.value))
			} else if cell.value != "" {
				fmt.Fprintf(&sheet, `<c r="%s%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, excelColumn(columnIndex+1), rowIndex+1, xmlText(cell.value))
			}
		}
		sheet.WriteString(`</row>`)
	}
	sheet.WriteString(`</sheetData></worksheet>`)

	files := []struct{ name, content string }{
		{"[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
		{"_rels/.rels", `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Monthly report" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`},
		{"xl/worksheets/sheet1.xml", sheet.String()},
	}
	for _, file := range files {
		writer, err := archive.Create(file.name)
		if err != nil {
			_ = archive.Close()
			return nil, err
		}
		if _, err := io.WriteString(writer, file.content); err != nil {
			_ = archive.Close()
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func xmlText(value string) string {
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(value))
	return escaped.String()
}

func excelColumn(number int) string {
	var column string
	for number > 0 {
		number--
		column = string(rune('A'+number%26)) + column
		number /= 26
	}
	return column
}

func hoursValue(minutes int) string {
	return strconv.FormatFloat(float64(minutes)/60, 'f', 2, 64)
}

func dayTypeLabel(dayType string) string {
	switch dayType {
	case "work":
		return "Working day"
	case "week_off":
		return "Week off"
	case "holiday":
		return "Holiday"
	case "leave":
		return "Leave"
	default:
		return dayType
	}
}

func makePDF(report monthResponse) []byte {
	var content strings.Builder
	pdfText(&content, 30, 555, 16, "Daymark Monthly Timesheet - "+report.Month)
	pdfText(&content, 30, 536, 9, fmt.Sprintf("Expected: %s    Actual: %s    Balance: %s    Daily average: %s    Working days: %d    Remaining workdays: %d",
		pdfHours(report.ExpectedMinutes), pdfHours(report.ActualMinutes), pdfHours(report.BalanceMinutes), pdfHours(report.AverageMinutes), report.EligibleDays, report.RemainingWorkingDays))

	columns := []struct{ title string; x, width float64 }{
		{"Date", 30, 75}, {"Weekday", 105, 82}, {"Day type", 187, 118}, {"In", 305, 62}, {"Out", 367, 62},
		{"Break min", 429, 70}, {"Worked h", 499, 88}, {"Expected h", 587, 88}, {"Balance h", 675, 100},
	}
	left, right := 30.0, 775.0
	pdfLine(&content, left, 510, right, 510)
	for _, column := range columns {
		pdfText(&content, column.x+3, 495, 8, column.title)
	}
	pdfLine(&content, left, 488, right, 488)
	for index, day := range report.Days {
		y := 473.0 - float64(index)*11
		values := []string{day.Date, day.Weekday, dayTypeLabel(day.DayType), day.ClockIn, day.ClockOut,
			strconv.Itoa(day.BreakMinutes), pdfHours(day.WorkedMinutes), pdfHours(day.ExpectedMinutes), pdfHours(day.BalanceMinutes)}
		for i, value := range values {
			pdfText(&content, columns[i].x+3, y, 7, value)
		}
		pdfLine(&content, left, y-4, right, y-4)
	}
	pdfText(&content, 30, 45, 8, "Generated from Daymark Timesheet. Durations are shown as decimal hours.")
	return assemblePDF(content.String())
}

func pdfHours(minutes int) string { return hoursValue(minutes) }

func pdfText(content *strings.Builder, x, y, size float64, value string) {
	var safe strings.Builder
	for _, char := range value {
		if char >= 32 && char <= 126 {
			safe.WriteRune(char)
		} else {
			safe.WriteByte('?')
		}
	}
	text := strings.NewReplacer(`\\`, `\\\\`, `(`, `\\(`, `)`, `\\)`).Replace(safe.String())
	fmt.Fprintf(content, "BT /F1 %.0f Tf %.2f %.2f Td (%s) Tj ET\n", size, x, y, text)
}

func pdfLine(content *strings.Builder, x1, y1, x2, y2 float64) {
	fmt.Fprintf(content, "0.75 w %.2f %.2f m %.2f %.2f l S\n", x1, y1, x2, y2)
}

func assemblePDF(stream string) []byte {
	objects := []string{
		`<< /Type /Catalog /Pages 2 0 R >>`,
		`<< /Type /Pages /Kids [3 0 R] /Count 1 >>`,
		`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 842 595] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>`,
		`<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>`,
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(stream), stream),
	}
	var output bytes.Buffer
	output.WriteString("%PDF-1.4\n")
	offsets := []int{0}
	for index, object := range objects {
		offsets = append(offsets, output.Len())
		fmt.Fprintf(&output, "%d 0 obj\n%s\nendobj\n", index+1, object)
	}
	xrefOffset := output.Len()
	fmt.Fprintf(&output, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, offset := range offsets[1:] {
		fmt.Fprintf(&output, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&output, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), xrefOffset)
	return output.Bytes()
}
