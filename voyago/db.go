package main

import (
	"database/sql"
	"errors"
	"log"

	"github.com/go-sql-driver/mysql"
)

var db *sql.DB

func connectDB() {
	dsn := "root:@tcp(127.0.0.1:3306)/voyago_db?parseTime=true&loc=Local"

	var err error
	db, err = sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal("Connection failed: ", err)
	}
	if err = db.Ping(); err != nil {
		log.Fatal("Connection failed: ", err)
	}
}

func mysqlErrNo(err error) uint16 {
	var me *mysql.MySQLError
	if errors.As(err, &me) {
		return me.Number
	}
	return 0
}