//go:build !windows

package ui

import "fmt"

// Item is one product shown in the left-hand list.
type Item struct {
	Name        string
	Detail      string
	ActionLabel string
}

// Actions are the callbacks invoked when the user clicks a button.
type Actions struct {
	OnCheckin func(product string)
	OnLogin   func(product string)
	OnRefresh func(product string)
	OnOpenLog func()
	OnSelect  func(product string) string
}

// Show prints the product list to the console (no GUI outside Windows).
func Show(items []Item, act Actions) {
	for _, it := range items {
		fmt.Println(it.Detail)
	}
}

// Update is a no-op outside Windows.
func Update(items []Item) {}

// Selected returns an empty string outside Windows.
func Selected() string { return "" }

// MessageBox prints to the console outside Windows.
func MessageBox(title, text string, isError ...bool) {
	fmt.Printf("== %s ==\n%s\n", title, text)
}

// Errorf prints an error outside Windows.
func Errorf(format string, a ...any) {
	fmt.Printf("错误: "+format+"\n", a...)
}
