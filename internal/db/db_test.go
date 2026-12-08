package db_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/db"
)

func TestOpenRejectsInvalidURLWithoutEchoingIt(t *testing.T) {
	_, err := db.Open(t.Context(), "postgres://app:app-password@db.example.internal:notaport/toolrack")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "app-password")
}
