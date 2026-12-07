package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type ColumnType int

const (
	TypeUnknown ColumnType = iota
	TypeString
	TypeInt
	TypeFloat
)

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

type Table struct {
	Name        string
	Columns     map[string]*Column
	PrimaryKeys []string
}

type Column struct {
	Name          string
	Type          ColumnType
	Nullable      bool
	Primary       bool
	AutoIncrement bool
	HasDefault    bool
}

type Record map[string]any

func (c *Column) IsRequired() bool {
	return !c.Nullable && !c.AutoIncrement && !c.HasDefault
}

func (c *Column) Validate(value any) error {
	switch value := value.(type) {
	case nil:
		if c.Nullable {
			return nil
		}
	case string:
		if c.Type == TypeString || c.Type == TypeUnknown {
			return nil
		}
	case json.Number:
		switch c.Type {
		case TypeInt:
			if _, err := value.Int64(); err == nil {
				return nil
			}
		case TypeFloat:
			if _, err := value.Float64(); err == nil {
				return nil
			}
		}
	}
	return c.invalidType()
}

func (c *Column) invalidType() error {
	return fmt.Errorf("field %s have invalid type", c.Name)
}

func (c *Column) lookupValue(raw string) any {
	if c.Type != TypeInt {
		return raw
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil
	}
	return value
}

func (c *Column) zeroValue() any {
	switch c.Type {
	case TypeInt:
		return int64(0)
	case TypeFloat:
		return float64(0)
	default:
		return ""
	}
}

func (t *Table) NewRecord(data Record) (Record, error) {
	record := make(Record, len(t.Columns))
	for name, col := range t.Columns {
		if col.AutoIncrement {
			continue
		}

		value, exists := data[name]
		if !exists {
			if col.IsRequired() {
				record[name] = col.zeroValue()
			}
			continue
		}

		if err := col.Validate(value); err != nil {
			return nil, err
		}
		record[name] = value
	}
	return record, nil
}

func (t *Table) UpdateRecord(data Record) (Record, error) {
	record := make(Record, len(data))
	for name, value := range data {
		col, exists := t.Columns[name]
		if !exists {
			continue
		}
		if col.Primary {
			return nil, col.invalidType()
		}
		if err := col.Validate(value); err != nil {
			return nil, err
		}
		record[name] = value
	}
	return record, nil
}

func (t *Table) scanRecords(rows *sql.Rows) ([]Record, error) {
	names, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	records := make([]Record, 0)
	dest := make([]any, len(names))
	for rows.Next() {
		record := make(Record, len(names))
		for i, name := range names {
			switch t.Columns[name].Type {
			case TypeInt:
				dest[i] = new(*int64)
			case TypeFloat:
				dest[i] = new(*float64)
			default:
				dest[i] = new(*string)
			}
			record[name] = dest[i]
		}

		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

func quoteIdentifier(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func getTableNames(db *sql.DB) ([]string, error) {
	rows, err := db.Query("SHOW TABLES")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

func getTableInfo(db *sql.DB, name string) (*Table, error) {
	rows, err := db.Query("SHOW COLUMNS FROM " + quoteIdentifier(name))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	table := &Table{Name: name, Columns: make(map[string]*Column)}
	for rows.Next() {
		var colName, typ, nullable, key, extra string
		var defaultValue sql.NullString
		if err := rows.Scan(&colName, &typ, &nullable, &key, &defaultValue, &extra); err != nil {
			return nil, err
		}

		column := &Column{
			Name:          colName,
			Type:          parseColumnType(typ),
			Nullable:      nullable == "YES",
			Primary:       key == "PRI",
			AutoIncrement: strings.Contains(extra, "auto_increment"),
			HasDefault:    defaultValue.Valid,
		}
		table.Columns[colName] = column
		if column.Primary {
			table.PrimaryKeys = append(table.PrimaryKeys, colName)
		}
	}
	return table, rows.Err()
}
