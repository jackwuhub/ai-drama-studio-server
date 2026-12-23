package models

import "testing"

func TestAttachPublishedTieredEstimatesUsesExactOffering(t *testing.T) {
	sample := &PublicTieredPriceEstimate{Points: "1.4976"}
	rows := []OperatorOffering{
		{Status: "published", Capability: "text", ModelID: "shared", OfferingID: "first"},
		{Status: "published", Capability: "text", ModelID: "shared", OfferingID: "different"},
		{Status: "draft", Capability: "text", OfferingID: "first"},
	}
	attachPublishedTieredEstimates(rows, []PublicModel{{OfferingID: "first", Capability: "text", Price: PublicPrice{Unit: "tiered", TieredEstimate: sample}}})
	if rows[0].PublishedTieredEstimate != sample || rows[1].PublishedTieredEstimate != nil || rows[2].PublishedTieredEstimate != nil {
		t.Fatal("only the matching published text offering should receive the estimate")
	}
}
