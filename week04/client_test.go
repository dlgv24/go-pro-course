package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestFindUsers(t *testing.T) {
	for _, tt := range testcases {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			tt.GenUsers()
			server := tt.GenServer()
			t.Cleanup(server.Close)
			client := tt.GenClient(server.URL)
			got, err := client.FindUsers(tt.req)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error %q, got nil", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("want error containing %q, got %q", tt.wantErr, err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got == nil {
				t.Fatal("got nil response")
			}
			if tt.want == nil {
				t.Fatal("missing expected response")
			}
			if got.NextPage != tt.want.NextPage {
				t.Errorf("NextPage: got %v, want %v", got.NextPage, tt.want.NextPage)
			}
			if len(got.Users) != len(tt.want.Users) {
				t.Fatalf("Users count: got %d, want %d", len(got.Users), len(tt.want.Users))
			}
			if tt.req.OrderBy != OrderByAsIs {
				if !tt.CheckOrder(got.Users) {
					t.Errorf("incorrect sorting: field=%q, order=%d", tt.req.OrderField, tt.req.OrderBy)
				}
				return
			}

			// Without sorting, compare every user in the original order.
			// Nil and empty slices are equivalent here.
			for i := range got.Users {
				if !reflect.DeepEqual(got.Users[i], tt.want.Users[i]) {
					t.Errorf("Users[%d]:\ngot  %+v\nwant %+v", i, got.Users[i], tt.want.Users[i])
				}
			}
		})
	}
}
