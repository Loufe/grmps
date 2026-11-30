package resource_test

import (
	"fmt"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestListTasksOrdersFiltersAndPaginatesMatches(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	for _, task := range []struct{ id, status, priority string }{{"S4", "Open", "9"}, {"S3", "Open", "1"}, {"S2", "Done", "1"}, {"S1", "Blocked", "5"}, {"S0", "Open", "1"}} {
		fake.SeedJSON(t, "sources", fmt.Sprintf(`{"handle":"h%s","gramps_id":"%s","tag_list":["todo"],"attribute_list":[{"type":"Status","value":"%s"},{"type":"Priority","value":"%s"}]}`, task.id, task.id, task.status, task.priority))
	}
	page := func(options resource.TaskListOptions) ([]string, resource.Collection) {
		t.Helper()
		result, err := resource.ListTasks(t.Context(), fake.Client(), options)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, record := range result.Records {
			ids = append(ids, record.Str("gramps_id"))
		}
		return ids, result
	}
	ids, result := page(resource.TaskListOptions{Paging: resource.Paging{Page: 2, Size: 2}})
	if fmt.Sprint(ids) != "[S1 S4]" || *result.Total != 4 || result.Complete || result.NextPage != nil {
		t.Fatal("second page of unfinished tasks", ids, result)
	}
	ids, result = page(resource.TaskListOptions{Paging: resource.Paging{Page: 1, Size: 2}, IncludeDone: true})
	if fmt.Sprint(ids) != "[S0 S2]" || *result.Total != 5 || result.Complete || result.NextPage == nil || *result.NextPage != 2 {
		t.Fatal("first page including Done", ids, result)
	}
	ids, result = page(resource.TaskListOptions{Paging: resource.Paging{Page: 1, Size: 1, All: true}, Statuses: []string{"open"}, Priority: "HIGH"})
	if fmt.Sprint(ids) != "[S0 S3]" || !result.Complete || result.NextPage != nil {
		t.Fatal("all matching high-priority open tasks", ids, result)
	}
	if ids, result = page(resource.TaskListOptions{Paging: resource.Paging{Page: 9, Size: 2}}); len(ids) != 0 || result.Records == nil || *result.Total != 4 {
		t.Fatal("page beyond the matching set", ids, result)
	}
}
