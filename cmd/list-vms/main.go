package main

import (
	"context"
	"fmt"
	"net/url"
	"os"

	"github.com/vmware/govmomi"
	"github.com/vmware/govmomi/find"
	"github.com/vmware/govmomi/vim25/mo"
)

func main() {
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "usage: list-vms <url> <user> <password>")
		os.Exit(2)
	}
	raw, user, pass := os.Args[1], os.Args[2], os.Args[3]
	u, err := url.Parse(raw)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	u.User = url.UserPassword(user, pass)

	ctx := context.Background()
	client, err := govmomi.NewClient(ctx, u, true)
	if err != nil {
		fmt.Println("login:", err)
		os.Exit(1)
	}
	defer client.Logout(ctx)

	api := client.Client.ServiceContent.About.ApiType
	fmt.Printf("# apiType=%s version=%s\n", api, client.Client.ServiceContent.About.Version)

	finder := find.NewFinder(client.Client, true)
	dcs, err := finder.DatacenterList(ctx, "*")
	if err != nil {
		fmt.Println("datacenters:", err)
		os.Exit(1)
	}
	for _, dc := range dcs {
		finder.SetDatacenter(dc)
		vms, err := finder.VirtualMachineList(ctx, "*")
		if err != nil {
			continue
		}
		for _, vm := range vms {
			var m mo.VirtualMachine
			if err := vm.Properties(ctx, vm.Reference(), []string{"name", "runtime.powerState"}, &m); err != nil {
				continue
			}
			if m.Runtime.PowerState == "poweredOff" {
				fmt.Printf("%s\t%s\t%s\n", dc.Name(), m.Name, vm.Reference().Value)
			}
		}
	}
}
