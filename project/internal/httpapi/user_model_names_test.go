package httpapi

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/jobs"
)

const (
	userTestInternalModel = "mdl-0123456789abcdef0123456789abcdef"
	userTestUnknownModel  = "mdl-abcdef0123456789abcdef0123456789"
	userTestCallName      = "image-v2+preview"
)

type userModelCatalogSpy struct {
	names    map[string]string
	lookups  [][]string
	resolves []string
	err      error
}

func (s *userModelCatalogSpy) Available() bool { return true }

func (s *userModelCatalogSpy) PublicCallNames(_ context.Context, ids []string) (map[string]string, error) {
	s.lookups = append(s.lookups, ids)
	return s.names, s.err
}

func (s *userModelCatalogSpy) ResolveCallName(_ context.Context, name string) (string, error) {
	s.resolves = append(s.resolves, name)
	if s.err != nil {
		return "", s.err
	}
	for id, candidate := range s.names {
		if candidate == name {
			return id, nil
		}
	}
	return name, nil
}

func TestProjectUserModelRows(t *testing.T) {
	catalog := &userModelCatalogSpy{names: map[string]string{userTestInternalModel: userTestCallName, userTestUnknownModel: userTestUnknownModel}}
	items := []jobs.Generation{
		{ModelID: userTestInternalModel, Model: "Image " + userTestInternalModel},
		{ModelID: userTestInternalModel, Model: "Image display name"},
		{ModelID: userTestUnknownModel, Model: userTestUnknownModel},
		{ModelID: "historic", Model: "Legacy display name"},
		{},
	}
	fields := func(row *jobs.Generation) (*string, *string) { return &row.ModelID, &row.Model }
	if err := projectUserModelRows(context.Background(), catalog, items, fields); err != nil {
		t.Fatal(err)
	}
	want := []jobs.Generation{
		{ModelID: userTestCallName, Model: userTestCallName},
		{ModelID: userTestCallName, Model: "Image display name"},
		{Model: "model"},
		{ModelID: "historic", Model: "Legacy display name"},
		{},
	}
	if !reflect.DeepEqual(catalog.lookups, [][]string{{userTestInternalModel, userTestUnknownModel, "historic"}}) || !reflect.DeepEqual(items, want) {
		t.Fatalf("lookups=%v items=%+v", catalog.lookups, items)
	}

	usage := []apikey.ModelUsage{{OfferingID: "stays-uuid", PublicModelID: userTestUnknownModel, Jobs: 7}}
	usageFields := func(row *apikey.ModelUsage) (*string, *string) { return &row.PublicModelID, nil }
	if err := projectUserModelRows(context.Background(), nil, usage, usageFields); err != nil || usage[0].PublicModelID != userTestUnknownModel {
		t.Fatalf("absent catalog must not change old installations: %+v %v", usage, err)
	}
	if err := projectUserModelRows(context.Background(), catalog, usage, usageFields); err != nil || usage[0] != (apikey.ModelUsage{OfferingID: "stays-uuid", Jobs: 7}) {
		t.Fatalf("unexpected key usage: %+v %v", usage, err)
	}
	catalog.err = errors.New("lookup failed")
	usage[0].PublicModelID = userTestUnknownModel
	if err := projectUserModelRows(context.Background(), catalog, usage, usageFields); err != catalog.err {
		t.Fatalf("lookup error masked: %v", err)
	}
}
