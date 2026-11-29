package money_test

import (
	"encoding/json"
	"fmt"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

func Example() {
	price, err := money.Parse("0.05")
	if err != nil {
		panic(err)
	}
	budget, _ := money.ParseUnits("120000")
	left, err := money.Sub(budget, price)
	if err != nil {
		panic(err)
	}
	b, _ := json.Marshal(map[string]money.Amount{"amount": price})

	fmt.Println(price.String(), price.Format())
	fmt.Println(left.Format(), price.Less(budget))
	fmt.Println(string(b))
	// Output:
	// 50000 0.050000
	// 0.070000 true
	// {"amount":"50000"}
}
