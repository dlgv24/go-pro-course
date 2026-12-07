package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

type CR map[string]any

type DbExplorer struct {
	conn   *sql.DB
	mux    *http.ServeMux
	tables map[string]*Table
}

func NewDbExplorer(conn *sql.DB) (*DbExplorer, error) {
	d := &DbExplorer{conn: conn, mux: http.NewServeMux(), tables: make(map[string]*Table)}

	d.mux.HandleFunc("GET /{$}", d.GetTables)
	d.mux.HandleFunc("GET /{table}", d.GetRows)
	d.mux.HandleFunc("GET /{table}/{id}", d.GetRow)
	d.mux.HandleFunc("PUT /{table}", d.PutRow)
	d.mux.HandleFunc("PUT /{table}/{$}", d.PutRow)
	d.mux.HandleFunc("POST /{table}/{id}", d.PostRow)
	d.mux.HandleFunc("DELETE /{table}/{id}", d.DeleteRow)

	names, err := getTableNames(conn)
	if err != nil {
		return nil, err
	}

	for _, name := range names {
		table, err := getTableInfo(conn, name)
		if err != nil {
			return nil, err
		}
		d.tables[name] = table
	}

	return d, nil
}

func (d *DbExplorer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mux.ServeHTTP(w, r)
}

func (d *DbExplorer) GetTables(w http.ResponseWriter, r *http.Request) {
	names := make([]string, 0, len(d.tables))
	for name := range d.tables {
		names = append(names, name)
	}
	sort.Strings(names)
	writeResponse(w, CR{"tables": names})
}

func (d *DbExplorer) GetRows(w http.ResponseWriter, r *http.Request) {
	table := d.requestTable(w, r)
	if table == nil {
		return
	}

	params := r.URL.Query()
	limit := paginationValue(params.Get("limit"), 5)
	offset := paginationValue(params.Get("offset"), 0)

	query := "SELECT * FROM " + quoteIdentifier(table.Name)
	if len(table.PrimaryKeys) > 0 {
		keys := make([]string, 0, len(table.PrimaryKeys))
		for _, key := range table.PrimaryKeys {
			keys = append(keys, quoteIdentifier(key))
		}
		query += " ORDER BY " + strings.Join(keys, ", ")
	}
	query += " LIMIT ? OFFSET ?"

	rows, err := d.conn.QueryContext(r.Context(), query, limit, offset)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	records, err := table.scanRecords(rows)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	writeResponse(w, CR{"records": records})
}

func (d *DbExplorer) GetRow(w http.ResponseWriter, r *http.Request) {
	table, key := d.requestRowTable(w, r)
	if table == nil {
		return
	}

	query := fmt.Sprintf("SELECT * FROM %s WHERE %s = ?", quoteIdentifier(table.Name), quoteIdentifier(key))
	rows, err := d.conn.QueryContext(r.Context(), query, table.Columns[key].lookupValue(r.PathValue("id")))
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	records, err := table.scanRecords(rows)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if len(records) == 0 {
		writeError(w, http.StatusNotFound, "record not found")
		return
	}

	writeResponse(w, CR{"record": records[0]})
}

func (d *DbExplorer) PutRow(w http.ResponseWriter, r *http.Request) {
	table, key := d.requestRowTable(w, r)
	if table == nil {
		return
	}

	data, err := decodeRecord(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	record, err := table.NewRecord(data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	columns := make([]string, 0, len(record))
	placeholders := make([]string, 0, len(record))
	args := make([]any, 0, len(record))
	for name, value := range record {
		columns = append(columns, quoteIdentifier(name))
		placeholders = append(placeholders, "?")
		args = append(args, value)
	}

	query := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		quoteIdentifier(table.Name), strings.Join(columns, ", "), strings.Join(placeholders, ", "))
	result, err := d.conn.ExecContext(r.Context(), query, args...)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	id := record[key]
	if id == nil {
		id, err = result.LastInsertId()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}

	writeResponse(w, CR{key: id})
}

func (d *DbExplorer) PostRow(w http.ResponseWriter, r *http.Request) {
	table, key := d.requestRowTable(w, r)
	if table == nil {
		return
	}

	data, err := decodeRecord(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	record, err := table.UpdateRecord(data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(record) == 0 {
		writeError(w, http.StatusBadRequest, "no fields to update")
		return
	}

	assignments := make([]string, 0, len(record))
	args := make([]any, 0, len(record)+1)
	for name, value := range record {
		assignments = append(assignments, quoteIdentifier(name)+" = ?")
		args = append(args, value)
	}
	args = append(args, table.Columns[key].lookupValue(r.PathValue("id")))

	query := fmt.Sprintf("UPDATE %s SET %s WHERE %s = ?",
		quoteIdentifier(table.Name), strings.Join(assignments, ", "), quoteIdentifier(key))
	result, err := d.conn.ExecContext(r.Context(), query, args...)
	writeAffectedRows(w, result, err, "updated")
}

func (d *DbExplorer) DeleteRow(w http.ResponseWriter, r *http.Request) {
	table, key := d.requestRowTable(w, r)
	if table == nil {
		return
	}

	query := fmt.Sprintf("DELETE FROM %s WHERE %s = ?", quoteIdentifier(table.Name), quoteIdentifier(key))
	result, err := d.conn.ExecContext(r.Context(), query, table.Columns[key].lookupValue(r.PathValue("id")))
	writeAffectedRows(w, result, err, "deleted")
}

func (d *DbExplorer) requestTable(w http.ResponseWriter, r *http.Request) *Table {
	table := d.tables[r.PathValue("table")]
	if table == nil {
		writeError(w, http.StatusNotFound, "unknown table")
	}
	return table
}

func (d *DbExplorer) requestRowTable(w http.ResponseWriter, r *http.Request) (*Table, string) {
	table := d.requestTable(w, r)
	if table == nil {
		return nil, ""
	}
	if len(table.PrimaryKeys) != 1 {
		w.WriteHeader(http.StatusInternalServerError)
		return nil, ""
	}
	return table, table.PrimaryKeys[0]
}

func paginationValue(raw string, fallback int) int {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		return fallback
	}
	return int(value)
}

func decodeRecord(r *http.Request) (Record, error) {
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()

	var record Record
	if err := decoder.Decode(&record); err != nil {
		return nil, err
	}
	if record == nil {
		return nil, fmt.Errorf("expected a JSON object")
	}
	return record, nil
}

func writeAffectedRows(w http.ResponseWriter, result sql.Result, err error, field string) {
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	count, err := result.RowsAffected()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	writeResponse(w, CR{field: count})
}

func writeResponse(w http.ResponseWriter, response CR) {
	writeJSON(w, http.StatusOK, CR{"response": response})
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, CR{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, body CR) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}
