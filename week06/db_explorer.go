package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

type CR map[string]any

type ColumnType int

const (
	TypeUnknown ColumnType = iota
	TypeString
	TypeInt
	TypeFloat
)

type DbExplorer struct {
	conn   *sql.DB
	mux    *http.ServeMux
	tables map[string]*Table
}

type Table struct {
	columns     map[string]Column
	PrimaryKeys []string
}

type Column struct {
	name          string
	typ           ColumnType
	nullable      bool
	primary       bool
	autoIncrement bool
}

func NewDbExplorer(conn *sql.DB) (*DbExplorer, error) {
	d := &DbExplorer{conn: conn, mux: http.NewServeMux(), tables: make(map[string]*Table)}

	d.mux.HandleFunc("GET /", d.GetTables)
	d.mux.HandleFunc("GET /{table}", d.GetRows)
	d.mux.HandleFunc("GET /{table}/{id}", d.GetRow)
	d.mux.HandleFunc("PUT /{table}/", d.PutRow)
	d.mux.HandleFunc("POST /{table}/{id}", d.PostRow)
	d.mux.HandleFunc("DELETE /{table}/{id}", d.DeleteRow)

	tables, err := getTableNames(conn)

	if err != nil {
		return nil, err
	}

	for _, table := range tables {
		tableInfo, err := getTableInfo(conn, table)
		if err != nil {
			return nil, err
		}
		d.tables[table] = tableInfo
	}

	return d, nil
}

func (d *DbExplorer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mux.ServeHTTP(w, r)
}

func (d *DbExplorer) GetTables(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	tableNames := make([]string, 0)
	for k := range d.tables {
		tableNames = append(tableNames, k)
	}
	sort.Strings(tableNames)

	ans := CR{
		"response": CR{
			"tables": tableNames,
		},
	}

	buf, _ := json.Marshal(ans)
	w.Write(buf)
}

func (d *DbExplorer) GetRows(w http.ResponseWriter, r *http.Request) {
	tableName := r.PathValue("table")

	if err := d.checkTable(w, tableName); err != nil {
		return
	}

	limit := r.URL.Query().Get("limit")
	offset := r.URL.Query().Get("offset")

	query := fmt.Sprintf("SELECT * FROM %s", tableName)

	if limit != "" {
		query = fmt.Sprintf("%s LIMIT %s", query, limit)
	}

	if offset != "" {
		query = fmt.Sprintf("%s OFFSET %s", query, offset)
	}

	rows, err := d.conn.Query(query)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	result := make([]CR, 0)

	dest := make([]any, len(d.tables[tableName].columns))

	table := d.tables[tableName]
	for i, name := range table.columnOrder {
		col := table.columns[name]
		switch col.typ {
		case TypeInt:
			dest[i] = new(*int64)

		case TypeFloat:
			dest[i] = new(*float64)

		case TypeString:
			dest[i] = new(*string)

		default:
			dest[i] = new(any)
		}
	}

	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		record := make(CR)

		for i, name := range table.columnOrder {
			record[name] = extractValue(dest[i])
		}

		result = append(result, record)
	}

	if err := rows.Err(); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	ans := CR{
		"response": CR{
			"records": result,
		},
	}

	buf, _ := json.Marshal(ans)
	w.WriteHeader(http.StatusOK)
	w.Write(buf)

}

func (d *DbExplorer) GetRow(w http.ResponseWriter, r *http.Request) {
	tableName := r.PathValue("table")
	id := r.PathValue("id")

	if err := d.checkTable(w, tableName); err != nil {
		return
	}

	query := fmt.Sprintf("SELECT * FROM %s WHERE `id` = %s", tableName, id)
	row := d.conn.QueryRow(query)
	if row.Err() != nil {
		w.WriteHeader(http.StatusOK)
		buf, _ := json.Marshal(CR{"error": row.Err().Error()})
		w.Write(buf)
		return
	}

	table := d.tables[tableName]

	dest := make([]any, len(table.columns))

	for i, name := range table.columnOrder {
		col := table.columns[name]
		switch col.typ {
		case TypeInt:
			dest[i] = new(*int64)

		case TypeFloat:
			dest[i] = new(*float64)

		case TypeString:
			dest[i] = new(*string)

		default:
			dest[i] = new(any)
		}
	}

	if err := row.Scan(dest...); errors.Is(err, sql.ErrNoRows) {
		w.WriteHeader(http.StatusNotFound)
		buf, _ := json.Marshal(CR{"error": "record not found"})
		w.Write(buf)
		return
	} else if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	record := make(CR)

	for i, name := range table.columnOrder {
		record[name] = extractValue(dest[i])
	}

	ans := CR{
		"response": CR{
			"record": record,
		},
	}

	buf, _ := json.Marshal(ans)
	w.WriteHeader(http.StatusOK)
	w.Write(buf)
}

func (d *DbExplorer) PutRow(w http.ResponseWriter, r *http.Request) {
	tableName := r.PathValue("table")

	if err := d.checkTable(w, tableName); err != nil {
		return
	}

	var data CR
	if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if len(data) == 0 {
		http.Error(w, "empty table", http.StatusBadRequest)
		return
	}

	if err := checkSchema(d.tables[tableName].columns, data); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	keys := make([]string, 0)
	values := make([]any, 0)
	placeholders := make([]string, 0)

	for key, value := range data {
		if d.tables[tableName].columns[key].autoIncrement {
			continue
		}

		keys = append(keys, "`"+key+"`")
		values = append(values, value)
		placeholders = append(placeholders, "?")
	}

	keysSQL := strings.Join(keys, ",")
	valuesSQL := strings.Join(placeholders, ",")

	query := fmt.Sprintf(
		"INSERT INTO `%s` (%s) VALUES (%s)",
		tableName, keysSQL, valuesSQL,
	)

	result, err := d.conn.ExecContext(r.Context(), query, values...)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	id, err := result.LastInsertId()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	json.NewEncoder(w).Encode(CR{
		"response": CR{
			"id": id,
		},
	})
}

func (d *DbExplorer) PostRow(w http.ResponseWriter, r *http.Request) {
	tableName := r.PathValue("table")
	id := r.PathValue("id")

	if err := d.checkTable(w, tableName); err != nil {
		return
	}

	var data CR
	if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if len(data) == 0 {
		http.Error(w, "empty table", http.StatusBadRequest)
		return
	}

	if _, ok := data["id"]; len(data) == 1 && ok {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(CR{
			"error": "field id have invalid type",
		})
		return
	}

	if err := checkSchema(d.tables[tableName].columns, data); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var pairs []string
	var args []any

	for key, value := range data {
		column, ok := d.tables[tableName].columns[key]

		if !ok || column.autoIncrement {
			continue
		}

		pairs = append(pairs, fmt.Sprintf("`%s` = ?",
			strings.ReplaceAll(key, "`", "``")))

		args = append(args, value)
	}

	if len(pairs) == 0 {
		http.Error(w, "Нет полей для обновления",
			http.StatusBadRequest)
		return
	}

	pairsSQL := strings.Join(pairs, ", ")

	query := fmt.Sprintf(
		"UPDATE `%s` SET %s WHERE `id` = ?",
		strings.ReplaceAll(tableName, "`", "``"),
		pairsSQL,
	)

	args = append(args, id)

	_, err := d.conn.ExecContext(
		r.Context(), query, args...,
	)

	if err != nil {
		http.Error(w, err.Error(),
			http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	json.NewEncoder(w).Encode(CR{
		"response": CR{
			"updated": 1,
		},
	})

}

func (d *DbExplorer) DeleteRow(w http.ResponseWriter, r *http.Request) {

}

func (d *DbExplorer) checkTable(w http.ResponseWriter, table string) error {
	if _, ok := d.tables[table]; !ok {
		w.WriteHeader(http.StatusNotFound)
		buf, _ := json.Marshal(CR{"error": "unknown table"})
		w.Write(buf)
		return errors.New("unknown table")
	}
	return nil
}

func checkSchema(cols map[string]Column, data CR) error {
	for key := range data {
		if _, ok := cols[key]; !ok {
			return fmt.Errorf("column '%s' does not exist", key)
		}
	}
	return nil
}

func getTableNames(db *sql.DB) ([]string, error) {
	rows, err := db.Query("SHOW TABLES")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tables := make([]string, 0)

	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}

		tables = append(tables, name)
	}

	return tables, rows.Err()
}

func getTableInfo(db *sql.DB, name string) (*Table, error) {
	query := fmt.Sprintf("SHOW COLUMNS FROM `%s`", name)

	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}

	table := &Table{
		columns:     make(map[string]Column),
		columnOrder: make([]string, 0),
	}

	for rows.Next() {
		var colName, typ, null, key, extra string
		var ignored any
		if err := rows.Scan(&colName, &typ, &null, &key, &ignored, &extra); err != nil {
			return nil, err
		}

		column := Column{
			name:          colName,
			typ:           parseColumnType(typ),
			nullable:      null == "YES",
			primary:       strings.HasPrefix(key, "PRI"),
			autoIncrement: extra == "auto_increment",
		}
		table.columns[colName] = column
		table.columnOrder = append(table.columnOrder, colName)
	}

	return table, rows.Err()
}

func parseColumnType(typ string) ColumnType {
	typ = strings.ToLower(typ)
	baseTyp := strings.FieldsFunc(typ, func(r rune) bool {
		return r == '(' || r == ' '
	})

	if len(baseTyp) == 0 {
		return TypeUnknown
	}

	switch baseTyp[0] {
	case "int", "tinyint", "smallint", "mediumint", "bigint":
		return TypeInt
	case "float", "double", "decimal":
		return TypeFloat
	case "varchar", "char", "nvarchar", "nchar", "text", "tinytext", "mediumtext", "longtext":
		return TypeString
	}

	return TypeUnknown
}
