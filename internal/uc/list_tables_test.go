package uc

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/databricks/databricks-sdk-go/service/catalog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ninilich/ucat/internal/backend"
)

// listTables through a fake workspace: all table types with type and format, columns by Position (not response order),
// system properties dropped, user properties kept, partitions by index. The same fake serves GetTableProperties:
// every property of the table (system ones too), a copy, and the error of a table that does not exist wrapped
// with its full name.
func TestListTables_AllTypesSortedSystemPropsFiltered(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.HasPrefix(r.URL.Path, "/api/2.1/unity-catalog/tables") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.URL.Path {
		case "/api/2.1/unity-catalog/tables/prod.silver.managed":
			_, _ = w.Write([]byte(`{"name":"managed","properties":{"clusterByAuto":"true","team":"data"}}`))
			return
		case "/api/2.1/unity-catalog/tables/prod.silver.missing":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error_code":"TABLE_DOES_NOT_EXIST","message":"no such table"}`))
			return
		}
		query = r.URL.RawQuery
		_, _ = w.Write([]byte(`{"tables":[
		 {"name":"managed","catalog_name":"prod","schema_name":"silver","table_type":"MANAGED","data_source_format":"DELTA",
		  "columns":[
		   {"name":"c","type_text":"INT","position":2,"nullable":true},
		   {"name":"a","type_text":"BIGINT","position":0,"nullable":false,"partition_index":2},
		   {"name":"b","type_text":"STRING","position":1,"nullable":true,"partition_index":1}],
		  "properties":{"clusterByAuto":"true","clusteringColumns":"[[\"a\"]]","clusteringColumnsIndexed":"x","team":"data"}},
		 {"name":"ext","catalog_name":"prod","schema_name":"silver","table_type":"EXTERNAL"},
		 {"name":"v","catalog_name":"prod","schema_name":"silver","table_type":"VIEW"}]}`))
	}))
	t.Cleanup(srv.Close)
	b := newTestBackend(t, srv, "wh")

	got, err := b.ListTables(t.Context(), backend.SchemaRef{UCCatalog: litProd, UCSchema: litSilver})
	require.NoError(t, err)
	assert.Contains(t, query, "catalog_name=prod")
	assert.Contains(t, query, "schema_name=silver")

	require.Len(t, got, 3, "EXTERNAL and VIEW are listed too: the consumers decide what they manage")
	tbl := got[0]
	assert.Equal(t, "managed", tbl.Name)
	assert.True(t, tbl.IsManagedDelta())
	assert.Equal(t, "EXTERNAL", got[1].TableType)
	assert.False(t, got[1].IsManagedDelta())
	assert.Equal(t, "VIEW", got[2].TableType)
	assert.False(t, got[2].IsManagedDelta())
	require.Len(t, tbl.Columns, 3)
	assert.Equal(t, []string{"a", "b", "c"}, []string{tbl.Columns[0].Name, tbl.Columns[1].Name, tbl.Columns[2].Name})
	assert.False(t, tbl.Columns[0].Nullable)
	assert.True(t, tbl.Columns[1].Nullable)
	assert.Equal(t, []string{"b", "a"}, tbl.Partitioning)
	assert.Equal(t, map[string]string{litTeam: litData}, tbl.Properties, "system properties are not user properties")
	assert.Equal(t, "prod", tbl.Catalog)
	assert.Equal(t, "silver", tbl.Schema)

	props, err := b.GetTableProperties(t.Context(), litProd, litSilver, "managed")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"clusterByAuto": "true", litTeam: litData}, props, "all properties, the system ones too")

	_, err = b.GetTableProperties(t.Context(), litProd, litSilver, "missing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "get table prod.silver.missing: ")
	assert.Contains(t, err.Error(), "no such table")
}

// partitionTable is a list element with the given columns: each is name plus a raw partition_index
// JSON fragment ("" = key absent).
func partitionTable(name string, cols ...[2]string) string {
	var cs []string
	for i, c := range cols {
		idx := ""
		if c[1] != "" {
			idx = `,"partition_index":` + c[1]
		}
		cs = append(cs, fmt.Sprintf(`{"name":%q,"type_text":"INT","position":%d%s}`, c[0], i, idx))
	}
	return fmt.Sprintf(`{"name":%q,"catalog_name":"prod","schema_name":"silver","table_type":"MANAGED","data_source_format":"DELTA","columns":[%s]}`,
		name, strings.Join(cs, ","))
}

// The API returns partition_index 0-based and only for partition columns; the real SDK ListAll decode
// marks the present key (0 included) in ForceSendFields. Mutations caught: `PartitionIndex > 0` or
// `!= 0` instead of ForceSendFields (loses "dt"), unsorted result, unstable sort, partitions of one
// table leaking into another, non-nil empty slice.
func TestListTables_Partitioning(t *testing.T) {
	body := `{"tables":[` + strings.Join([]string{
		partitionTable("single", [2]string{"a", ""}, [2]string{"dt", "0"}, [2]string{"b", ""}),
		partitionTable("two_unordered", [2]string{"r", "1"}, [2]string{"x", ""}, [2]string{"dt", "0"}),
		partitionTable("mixed", [2]string{"n", ""}, [2]string{"p", "0"}, [2]string{"q", ""}, [2]string{"z", "1"}),
		partitionTable("none", [2]string{"a", ""}, [2]string{"b", ""}),
		partitionTable("equal", [2]string{"e2", "1"}, [2]string{"e1", "1"}, [2]string{"f", "0"}, [2]string{"e0", "1"}),
		`{"name":"nocols","catalog_name":"prod","schema_name":"silver","table_type":"VIEW"}`,
	}, ",") + `]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	b := newTestBackend(t, srv, "wh")

	got, err := b.ListTables(t.Context(), backend.SchemaRef{UCCatalog: litProd, UCSchema: litSilver})
	require.NoError(t, err)
	parts := map[string][]string{}
	for _, tbl := range got {
		parts[tbl.Name] = tbl.Partitioning
	}
	assert.Equal(t, map[string][]string{
		"single":        {"dt"},
		"two_unordered": {"dt", "r"},
		"mixed":         {"p", "z"},
		"none":          nil,
		"equal":         {"f", "e2", "e1", "e0"},
		"nocols":        nil,
	}, parts)
	assert.Nil(t, parts["none"], "nil, not an empty slice")
	assert.Nil(t, parts["nocols"])
}

// GUARD for the comment of partitionColumns: the SDK decoder must list PartitionIndex in ForceSendFields
// exactly for the columns whose JSON carries the key (0 included). If a future SDK changes this (pointer
// field, no ForceSendFields), this test fails and partitionColumns must switch to the new way.
func TestSDKDecode_PartitionIndexPresenceInForceSendFields(t *testing.T) {
	raw := `{"tables":[{"name":"t","columns":[
	  {"name":"plain","position":0},
	  {"name":"p0","position":1,"partition_index":0},
	  {"name":"p1","position":2,"partition_index":1}]}]}`
	var resp catalog.ListTablesResponse
	require.NoError(t, json.Unmarshal([]byte(raw), &resp))
	require.Len(t, resp.Tables, 1)
	cols := resp.Tables[0].Columns
	require.Len(t, cols, 3)
	assert.NotContains(t, cols[0].ForceSendFields, fldPartitionIndex, "absent key")
	assert.Contains(t, cols[1].ForceSendFields, fldPartitionIndex, "explicit 0 must be marked as present")
	assert.Contains(t, cols[2].ForceSendFields, fldPartitionIndex)
	assert.Equal(t, 0, cols[1].PartitionIndex)
	assert.Equal(t, 1, cols[2].PartitionIndex)
	assert.Equal(t, []string{"p0", "p1"}, partitionColumns(cols))
	assert.Equal(t, []string{"p0", "p1"}, mapTableInfo(resp.Tables[0]).Partitioning)
}

// Paging through the real SDK ListAll: next_page_token causes another request with page_token, results are
// concatenated, partitions stay with their table, every request carries catalog_name and schema_name.
// Mutations caught: not following next_page_token, overwriting instead of appending. A broken handler
// cannot loop forever: HTTP 500 after 5 requests.
func TestListTables_Paging(t *testing.T) {
	var queries []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/2.1/unity-catalog/tables" { // the SDK may probe host metadata first
			w.WriteHeader(http.StatusNotFound)
			return
		}
		queries = append(queries, r.URL.Query())
		if len(queries) > 5 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if r.URL.Query().Get("page_token") == "" {
			_, _ = fmt.Fprintf(w, `{"tables":[%s],"next_page_token":"p2"}`, partitionTable("t1", [2]string{"dt", "0"}))
			return
		}
		_, _ = fmt.Fprintf(w, `{"tables":[%s]}`, partitionTable("t2", [2]string{"k", "1"}, [2]string{"j", "0"}))
	}))
	t.Cleanup(srv.Close)
	b := newTestBackend(t, srv, "wh")

	got, err := b.ListTables(t.Context(), backend.SchemaRef{UCCatalog: litProd, UCSchema: litSilver})
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "t1", got[0].Name)
	assert.Equal(t, []string{"dt"}, got[0].Partitioning)
	assert.Equal(t, "t2", got[1].Name)
	assert.Equal(t, []string{"j", "k"}, got[1].Partitioning)

	require.Len(t, queries, 2)
	for i, tok := range []string{"", "p2"} {
		assert.Equal(t, "prod", queries[i].Get("catalog_name"))
		assert.Equal(t, "silver", queries[i].Get("schema_name"))
		assert.Equal(t, tok, queries[i].Get("page_token"))
	}
}

// An HTTP error status is an error with nothing partial returned. Mutation caught: swallowing the API error.
func TestListTables_Errors(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"http error":   {http.StatusForbidden, `{"error_code":"PERMISSION_DENIED","message":"no access to schema"}`, "no access to schema"},
		"server error": {http.StatusInternalServerError, `{"error_code":"INTERNAL_ERROR","message":"boom"}`, "boom"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			b := newTestBackend(t, srv, "wh")
			got, err := b.ListTables(t.Context(), backend.SchemaRef{UCCatalog: litProd, UCSchema: litSilver})
			require.Error(t, err)
			assert.Nil(t, got)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}
