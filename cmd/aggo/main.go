package main

import (
	"os"

	"github.com/CeChat/agit-go/internal/adapter/all"
	"github.com/CeChat/agit-go/internal/commands"
)

func main() {
	all.RegisterAll()
	os.Exit(commands.Execute())
}
