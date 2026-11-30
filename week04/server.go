package main

import (
	"cmp"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
)

const SECRET_TOKEN = "s1mple_1337"

type Row struct {
	Id        int    `xml:"id"`
	FirstName string `xml:"first_name"`
	LastName  string `xml:"last_name"`
	Age       int    `xml:"age"`
	About     string `xml:"about"`
	Gender    string `xml:"gender"`
}

var errBadOrderField = errors.New("ErrorBadOrderField")

var allowedOrderFields = map[string]struct{}{
	"":     {},
	"id":   {},
	"age":  {},
	"name": {},
}

func parseQuery(r *http.Request) (SearchRequest, error) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))

	query := r.URL.Query().Get("query")
	orderField := r.URL.Query().Get("order_field")
	_, ok := allowedOrderFields[orderField]
	if !ok {
		return SearchRequest{}, errBadOrderField
	}
	orderBy, _ := strconv.Atoi(r.URL.Query().Get("order_by"))

	if orderBy < -1 || orderBy > 1 {
		return SearchRequest{}, fmt.Errorf("order_by must be between -1 and 1")
	}

	return SearchRequest{
		Limit:      limit,
		Offset:     offset,
		Query:      query,
		OrderField: orderField,
		OrderBy:    orderBy,
	}, nil
}

func getUsersFromXML(filename string, req *SearchRequest) ([]User, error) {
	f, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	decoder := xml.NewDecoder(f)

	var users []User
	start := req.Offset
	end := req.Offset + req.Limit
	var userInd int

	for {
		token, err := decoder.Token()

		if err == io.EOF {
			break
		}

		if err != nil {
			return nil, err
		}

		switch element := token.(type) {
		case xml.StartElement:
			if element.Name.Local == "row" {
				var row Row

				err := decoder.DecodeElement(&row, &element)
				if err != nil {
					return nil, err
				}
				user := User{
					Id:     row.Id,
					Name:   row.FirstName + " " + row.LastName,
					Age:    row.Age,
					About:  row.About,
					Gender: row.Gender,
				}

				if !strings.Contains(user.Name, req.Query) && !strings.Contains(user.About, req.Query) {
					continue
				}

				if start <= userInd && userInd < end {
					users = append(users, user)
				}

				userInd++

			}
		}

	}

	if req.OrderBy == OrderByAsIs {
		return users, nil
	}

	reverse := false
	if req.OrderBy == OrderByDesc {
		reverse = true
	}

	if req.OrderField == "id" {
		slices.SortFunc(users, func(a, b User) int {
			res := cmp.Compare(a.Id, b.Id)
			if reverse {
				return -res
			}
			return res
		})
	} else if req.OrderField == "age" {
		slices.SortFunc(users, func(a, b User) int {
			res := cmp.Compare(a.Age, b.Age)
			if reverse {
				return -res
			}
			return res
		})
	} else {
		slices.SortFunc(users, func(a, b User) int {
			res := cmp.Compare(a.Name, b.Name)
			if reverse {
				return -res
			}
			return res
		})
	}

	return users, nil
}

func sendErrorResponse(w http.ResponseWriter, err error, status int) {
	errResp := SearchErrorResponse{}
	errResp.Error = err.Error()
	raw, _ := json.Marshal(errResp)
	w.WriteHeader(status)
	w.Write(raw)
}

func SearchServer(w http.ResponseWriter, r *http.Request) {

	token := r.Header.Get("AccessToken")

	if token != SECRET_TOKEN {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	w.Header().Set("Content-Type", "application/json")

	req, err := parseQuery(r)
	if err != nil {
		sendErrorResponse(w, err, http.StatusBadRequest)
		return
	}

	users, err := getUsersFromXML("dataset.xml", &req)

	if err != nil {
		sendErrorResponse(w, err, http.StatusInternalServerError)
		return
	}

	raw, _ := json.Marshal(users)

	w.WriteHeader(http.StatusOK)
	w.Write(raw)
}
