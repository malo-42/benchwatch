// Package store provides access to the PostgreSQL database.
//
// The queries live in queries/*.sql; sqlc generates their Go code
// (models.go, *.sql.go, copyfrom.go: do not edit them) and checks them
// against the schema of the migrations. Every query is parameterized. The
// rest of the package is written by hand: Open, transactions with Tx and
// InTx, Migrate, and the repository Settings.
package store
