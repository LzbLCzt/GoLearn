package main

import (
	"fmt"
	"time"

	"git.woa.com/polaris/polaris-go/v2/api"
	schedule "git.woa.com/polaris/polaris-schedule-go"
)

func main() {
	cfg := api.NewConfiguration()
	cfg.GetGlobal().GetServerConnector().SetAddresses([]string{"9.141.64.64:8081"})
	consumer, err := schedule.NewScheduleConsumerByConfig(cfg)
	if err != nil {
		panic(err)
	}
	for i := 0; i < 10; i++ {
		req := &api.GetOneInstanceRequest{}
		req.Service = "lzb_llm_test"
		req.Namespace = "Test"
		req.HashKey = []byte("abc")
		resp, err := consumer.GetOneInstance(req)
		if err != nil {
			panic(err)
		}
		fmt.Println(resp.GetInstances()[0])
		time.Sleep(1 * time.Second)
	}
}
