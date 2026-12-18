package main

import (
	"fmt"
	"log"
)

func printPending(s *Store, label string) {
	fmt.Println(label)
	for _, task := range s.Pending() {
		fmt.Printf("  %s  %s\n", task.ID, task.Title)
	}
}

func main() {
	store := NewStore()
	if err := SeedDemo(store); err != nil {
		log.Fatal(err)
	}
	printPending(store, "pending before:")
	if err := store.Complete("T-002"); err != nil {
		log.Fatal(err)
	}
	printPending(store, "pending after completing T-002:")
}
