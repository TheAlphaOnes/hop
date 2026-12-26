package hop_test

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/TheAlphaOnes/hop/sdk/go"
)

func Example() {
	h := &hop.Hop{Program: os.Getenv("HOP_BIN"), Home: os.Getenv("HOP_HOME")} // empty: the usual ones
	r, err := h.Machine("box").Run(context.Background(), hop.Shell("echo hello from box"), hop.Options{})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%sexit code %d\n", r.Stdout, r.Code)
	// Output:
	// hello from box
	// exit code 0
}
