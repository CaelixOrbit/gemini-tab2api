//go:build (windows || darwin || linux) && !ios && !android

package main

type GreetService struct{}

func (g *GreetService) Greet(name string) string {
	return "Hello " + name + "!"
}
