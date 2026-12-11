package sub2api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// HasExternalUsage checks the timestamp on each matching record because the
// administration API accepts day-level bounds only.
func (c *Client) HasExternalUsage(ctx context.Context, accountID, probeGroupID, probeKeyID int64, since time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	const pageSize = 100
	q := url.Values{
		"account_id":  {ident(accountID)},
		"start_date":  {since.UTC().Format(time.DateOnly)},
		"end_date":    {time.Now().UTC().Format(time.DateOnly)},
		"timezone":    {"UTC"},
		"sort_by":     {"created_at"},
		"sort_order":  {"desc"},
		"exact_total": {"true"},
		"page_size":   {strconv.Itoa(pageSize)},
	}
	for page := 1; page <= 10; page++ {
		q.Set("page", strconv.Itoa(page))
		var response struct {
			Items *[]Usage `json:"items"`
			Total *int     `json:"total"`
		}
		if err := c.call(ctx, http.MethodGet, "/usage", q, nil, &response); err != nil {
			return false, err
		}
		if response.Items == nil || response.Total == nil || *response.Total < 0 ||
			len(*response.Items) != min(pageSize, max(0, *response.Total-(page-1)*pageSize)) {
			return false, errors.New("incomplete Sub2API usage page")
		}
		for _, row := range *response.Items {
			if row.AccountID != accountID || row.CreatedAt.IsZero() || row.APIKeyID <= 0 {
				return false, errors.New("invalid row in Sub2API usage check")
			}
			if row.CreatedAt.After(since) && row.APIKeyID != probeKeyID && row.GroupID != probeGroupID {
				return true, nil
			}
		}
		if page*pageSize >= *response.Total {
			return false, nil
		}
	}
	return false, errors.New("usage scan limit reached")
}
