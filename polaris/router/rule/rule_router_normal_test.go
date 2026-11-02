package rule

import (
	"fmt"
	"testing"
	"time"

	"git.woa.com/polaris/polaris-go/v2/api"
	"git.woa.com/polaris/polaris-go/v2/pkg/model"
)

func TestRuleRouterNormal(t *testing.T) {
	consumer, err := api.NewConsumerAPI()
	if err != nil {
		t.Fatalf("failed to create consumer: %v", err)
	}
	req := &api.GetOneInstanceRequest{}
	req.Namespace = "Test"
	req.Service = "trpc.tcop.cmdb.Monitor"

	req.SourceService = &model.ServiceInfo{
		Namespace: testSrcNamespace,
		Service:   testSrcService,
		Metadata: map[string]string{
			"deploy_set": "",
		},
	}

	for i := 0; i < 10; i++ {

		rsp, err := consumer.GetOneInstance(req)
		if err != nil {
			t.Fatalf("fail to get one instance, err: %v", err)
		}
		if len(rsp.Instances) == 0 {
			t.Fatalf("empty instances")
		}
		ins := rsp.Instances[0]
		key := fmt.Sprintf("%s:%d", ins.GetHost(), ins.GetPort())
		fmt.Println(key)
		time.Sleep(1 * time.Second)
	}
}
