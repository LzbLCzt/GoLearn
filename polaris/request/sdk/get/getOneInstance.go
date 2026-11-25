package main

import (
	"fmt"
	"time"

	"git.woa.com/polaris/polaris-go/v2/api"
	goSDKConfig "git.woa.com/polaris/polaris-go/v2/pkg/config"
)

type ServiceKey struct {
	//命名空间
	Namespace string
	//服务名
	Service string
}

func (s ServiceKey) String() string {
	return fmt.Sprintf("{namespace: \"%s\", service: \"%s\"}", s.Namespace, s.Service)
}

func main() {
	cfg := api.NewConfiguration()
	Consumer, _ := api.NewConsumerAPIByConfig(cfg)

	for i := 0; i < 1000; i++ {
		req := api.GetOneInstanceRequest{}
		req.Service = "polaris.global.scheduler"
		req.Namespace = "Polaris"
		req.LbPolicy = goSDKConfig.DefaultLoadBalancerRingHash
		svc := &ServiceKey{
			Namespace: "Development",
			Service:   "ModelService-gptwu",
		}
		req.HashKey = []byte(svc.String())
		req.ReplicateCount = 1
		rsp, err := Consumer.GetOneInstance(&req)
		if err != nil {
			fmt.Printf("fail to get instance, err is %v", err)
			return
		}
		for _, inst := range rsp.Instances {
			fmt.Printf("instance %s:%d\n", inst.GetHost(), inst.GetPort())
		}
		fmt.Println("")

		time.Sleep(2 * time.Second)
	}

}
