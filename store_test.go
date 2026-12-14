package main

import (
	"reflect"
	"testing"
)

func TestSplitSQLStatementsPreservesSemicolonsInCommentsAndStrings(t *testing.T) {
	input := "CREATE TABLE one (value TEXT); -- a comment; with punctuation\nINSERT INTO one VALUES('left;right'); /* block; comment */ CREATE TABLE two (value TEXT);"
	want := []string{
		"CREATE TABLE one (value TEXT)",
		" -- a comment; with punctuation\nINSERT INTO one VALUES('left;right')",
		" /* block; comment */ CREATE TABLE two (value TEXT)",
	}
	got := splitSQLStatements(input)
	if !reflect.DeepEqual(got, want) { t.Fatalf("splitSQLStatements = %#v, want %#v", got, want) }
}
