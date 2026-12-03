package main

import (
	"fmt"
	"time"

	"git.code.oa.com/polaris/polaris-go/api"
	"git.code.oa.com/polaris/polaris-go/pkg/config"
	"git.code.oa.com/polaris/polaris-go/pkg/model"
)

func main() {
	cfg := api.NewConfiguration()
	cfg.GetGlobal().GetAPI().GetLocation().SetEnableUpdate(false) // 关闭定时更新自身地域信息
	cfg.GetGlobal().GetAPI().GetLocation().SetRegion("华南")
	cfg.GetGlobal().GetAPI().GetLocation().SetZone("深圳")
	cfg.GetGlobal().GetAPI().GetLocation().SetCampus("深圳四区")
	cfg.GetConsumer().GetServiceRouter().SetChain([]string{
		config.DefaultServiceRouterNearbyBased,
		//config.DefaultServiceRouterRuleBased,
	})
	//cfg.GetConsumer().GetServiceRouter().GetNearbyConfig().SetMatchLevel("campus")
	ConsumerOld, err := api.NewConsumerAPIByConfig(cfg)
	//ConsumerOld, err := api.NewConsumerAPIByFile("./polaris.yaml")
	if err != nil {
		fmt.Printf("new consumer api by default config file failed, err: %v", err)
		return
	}
	time.Sleep(3 * time.Second)
	req := &api.GetOneInstanceRequest{
		model.GetOneInstanceRequest{
			Service:   "lzb_nearby_router",
			Namespace: "Test",
			SourceService: &model.ServiceInfo{
				Namespace: "Test",
				//Service:   "global_scheduler_test",
			},
		},
	}
	for i := 0; i < 1000; i++ {
		instance, err := ConsumerOld.GetOneInstance(req)
		ins := instance.GetInstances()[0]
		if err != nil {
			fmt.Errorf("get one instance failed, err: %v", err)
		}
		fmt.Printf("instance: %v\n", fmt.Sprintf("%s:%d:%s", ins.GetHost(), ins.GetPort(), ins.GetCampus()))
		time.Sleep(1 * time.Second)
	}
}
